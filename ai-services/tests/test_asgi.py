"""直接驱动 ASGI 的分块、慢发送和断连时序，真实 TLS 监听另见 test_server_tls_handshake。"""

import asyncio
import io
import json
import threading
import unittest
from contextlib import redirect_stderr
from unittest.mock import patch

from grading_agent.app import GradingAgentApplication
from grading_agent.asgi import create_app
from grading_agent.errors import AgentError
from grading_agent.model_runtime import ModelRuntime
from helpers import FakeModel, settings, valid_request


class ASGITests(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        self.runtime = GradingAgentApplication(settings(), model=FakeModel())
        self.runtime.refresh_readiness()
        self.app = create_app(self.runtime, service_name="grading-agent", enable_grading=True, enable_documents=True)
        self.authorization = (b"authorization", f"Bearer {self.runtime.settings.service_token}".encode())

    async def request(self, path, *, method="POST", chunks=(b"{}",), headers=None, extra=(), send=None,
                      disconnect=None, no_read=False, raw_path=None, query=b"", reading=None):
        if headers is None:
            headers = [self.authorization, (b"content-type", b"application/json"),
                       (b"content-length", str(sum(map(len, chunks))).encode())]
        scope = {
            "type": "http", "path": path, "method": method, "headers": [*headers, *extra],
            "query_string": query, "raw_path": raw_path or path.encode(),
        }
        remaining = list(chunks)
        messages = []

        async def receive():
            if no_read:
                raise AssertionError("request body read before rejecting request")
            if reading is not None:
                reading.put_nowait(True)
            if remaining:
                return {"type": "http.request", "body": remaining.pop(0), "more_body": bool(remaining)}
            await (disconnect or asyncio.Event()).wait()
            return {"type": "http.disconnect"}

        async def capture(message):
            messages.append(message)
            if send is not None:
                await send(message)

        await self.app(scope, receive, capture)
        return messages

    async def test_rejects_invalid_requests_before_reading_body(self):
        json_type = (b"content-type", b"application/json")
        valid = [self.authorization, json_type]
        for path, headers, status, schema in (
            ("/grading/grade", [], 401, "grading-agent-v1"),
            ("/grading/grade", [*valid, self.authorization], 401, "grading-agent-v1"),
            ("/grading/grade-v2", [self.authorization], 415, "grading-agent-v2"),
            ("/grading/grade-v2", valid, 411, "grading-agent-v2"),
            ("/grading/grade-v2", [*valid, (b"content-length", b"8388609")], 413, "grading-agent-v2"),
            ("/grading/grade-image-v3", [*valid, (b"content-length", b"0")], 413, "grading-image-v3"),
            ("/paper/parse", [*valid, (b"content-length", b"50331649")], 413, "grading-agent-v1"),
            ("/grading/grade", [*valid, (b"content-length", b"2"), (b"transfer-encoding", b"chunked")],
             411, "grading-agent-v1"),
        ):
            with self.subTest(path=path, status=status):
                start, body = await self.request(
                    path, headers=headers, extra=[(b"idempotency-key", b"sg-rejected")], no_read=True,
                )
                payload = json.loads(body["body"])
                self.assertEqual(start["status"], status)
                self.assertEqual(payload["schema_version"], schema)
                self.assertEqual(payload["request_id"], "")
        self.assertEqual(self.runtime.model.calls, [])

    async def test_streamed_input_must_match_declared_length_and_decode(self):
        headers = [self.authorization, (b"content-type", b"application/json"), (b"content-length", b"2")]
        for chunks, status in (((b"{", b"}!"), 413), ((b"{",), 400), ((b"\xff", b"}"), 400)):
            with self.subTest(status=status):
                start, _ = await self.request("/grading/grade", chunks=chunks, headers=headers)
                self.assertEqual(start["status"], status)
        self.assertEqual(self.runtime.model.calls, [])

    async def test_stalled_upload_releases_document_capacity(self):
        headers = [self.authorization, (b"content-type", b"application/json"), (b"content-length", b"2")]
        with patch("grading_agent.asgi.BODY_IDLE_SECONDS", 0.01):
            # 超过整组容量的连续超时都应返回 408。泄漏名额会使后续请求收到 503。
            for _ in range(5):
                start, body = await self.request("/paper/parse", headers=headers, chunks=())
                self.assertEqual(start["status"], 408)
                self.assertTrue(json.loads(body["body"])["error"]["retryable"])

    async def test_encoded_paths_and_query_strings_do_not_create_aliases_or_leak_to_logs(self):
        output = io.StringIO()
        with redirect_stderr(output):
            for path, raw_path, query in (("/ready", b"/%72eady", b""), ("/ready", b"/ready", b"private=yes"),
                                          ("/ready/", b"/ready/", b"")):
                start, _ = await self.request(path, method="GET", raw_path=raw_path, query=query, no_read=True)
                self.assertEqual(start["status"], 404)
        self.assertEqual([json.loads(row)["route"] for row in output.getvalue().splitlines()], ["unmatched"] * 3)

    async def test_saturated_grading_correlates_only_a_single_safe_idempotency_key(self):
        # 让八个上传停在首次读包，实际占满评分名额，不触发模型。Go 按业务请求号核对错误，访问日志仍用追踪号。
        reading = asyncio.Queue()
        disconnect = asyncio.Event()
        headers = [self.authorization, (b"content-type", b"application/json"), (b"content-length", b"2")]
        pending = [asyncio.create_task(self.request(
            "/grading/grade", headers=headers, chunks=(), reading=reading, disconnect=disconnect,
        )) for _ in range(8)]
        trace = b"1234567890abcdef"

        async def check_busy(path, schema, keys, expected_id):
            extra = [(b"x-request-id", trace)] + [(b"idempotency-key", key) for key in keys]
            start, body = await self.request(path, extra=extra, no_read=True)
            self.assertEqual(start["status"], 503)
            self.assertEqual(dict(start["headers"])[b"x-request-id"], trace)
            payload = json.loads(body["body"])
            self.assertEqual(payload["schema_version"], schema)
            self.assertEqual(payload["request_id"], expected_id)
            self.assertEqual(payload["error"]["code"], "model_unavailable")
            self.assertIs(payload["error"]["retryable"], bool(expected_id))

        try:
            for _ in pending:
                await asyncio.wait_for(reading.get(), timeout=3)
            output = io.StringIO()
            with redirect_stderr(output):
                for path, schema, key in (
                    ("/grading/grade", "grading-agent-v1", b"sg-12345"),
                    ("/grading/grade-v2", "grading-agent-v2", b"a" * 128),
                    ("/grading/grade-image-v3", "grading-image-v3", b"panel:abc:primary"),
                    ("/grading/observe-image-v3", "grading-image-v3", b"observe.a_b"),
                    ("/grading/probe-image-v3", "grading-image-v3", b"probe-123"),
                ):
                    with self.subTest(path=path):
                        await check_busy(path, schema, [key], key.decode())
                for keys in ([], [b"sg-12345"] * 2, [b"short"], [b"a" * 129], [b"bad value"], [b"sg-12345\n"],
                             [b"sg-12345,sg-67890"], [b"sg-12345\xff"], [b"-bad-start"]):
                    with self.subTest(keys=keys):
                        await check_busy("/grading/grade", "grading-agent-v1", keys, "")
            self.assertEqual({json.loads(line)["request_id"] for line in output.getvalue().splitlines()}, {trace.decode()})
            self.assertEqual(self.runtime.model.calls, [])
        finally:
            disconnect.set()
            await asyncio.gather(*pending)

    async def test_saturated_document_requests_do_not_block_grading_or_cached_readiness(self):
        release = threading.Event()
        entered = asyncio.Queue()
        loop = asyncio.get_running_loop()

        def hold_document(*_args):
            loop.call_soon_threadsafe(entered.put_nowait, True)
            if not release.wait(timeout=8):
                raise TimeoutError
            return {"status": "complete"}

        with patch("grading_agent.document_ai_service.execute", side_effect=hold_document):
            pending = [asyncio.create_task(self.request("/paper/parse")) for _ in range(4)]
            try:
                for _ in pending:
                    await asyncio.wait_for(entered.get(), timeout=3)
                start, body = await self.request(
                    "/paper/parse", extra=[(b"idempotency-key", b"sg-document")], no_read=True,
                )
                payload = json.loads(body["body"])
                self.assertEqual(start["status"], 503)
                self.assertTrue(payload["error"]["retryable"])
                self.assertEqual(payload["request_id"], "")
                start, _ = await self.request("/ready", method="GET", no_read=True)
                self.assertEqual(start["status"], 200)
                payload = valid_request()
                encoded = json.dumps(payload).encode()
                start, _ = await self.request(
                    "/grading/grade", chunks=(encoded[:100], encoded[100:]),
                    extra=[(b"idempotency-key", payload["request_id"].encode())],
                )
                self.assertEqual(start["status"], 200)
            finally:
                release.set()
                results = await asyncio.gather(*pending)
            self.assertTrue(all(result[0]["status"] == 200 for result in results))
            self.assertEqual((await self.request("/paper/parse"))[0]["status"], 200)

    async def test_slow_stream_waits_for_send_and_disconnect_stops_the_next_step(self):
        # 模拟第一帧下游一直不可写。只有 ASGI send 完成后，解析器才能执行下一步。
        for abort in (False, True):
            with self.subTest(abort=abort):
                await self._assert_stream_backpressure(abort)

    async def _assert_stream_backpressure(self, abort):
        first_write = asyncio.Event()
        writable = asyncio.Event()
        disconnected = asyncio.Event()
        continued = threading.Event()
        exited = threading.Event()

        def parse(_payload, progress):
            try:
                progress({"step": 1})
                continued.set()
                return {"step": 2}
            finally:
                exited.set()

        async def send(message):
            if message.get("more_body"):
                first_write.set()
                await writable.wait()

        with patch("grading_agent.document_ai_service.prepare_parser") as prepare:
            prepare.return_value.parse.side_effect = parse
            pending = asyncio.create_task(self.request(
                "/paper/parse", extra=[(b"accept", b"application/x-ndjson")], send=send, disconnect=disconnected,
            ))
            try:
                await asyncio.wait_for(first_write.wait(), timeout=3)
                self.assertFalse(await asyncio.to_thread(continued.wait, 0.05))
                if abort:
                    disconnected.set()
                else:
                    writable.set()
                messages = await asyncio.wait_for(pending, timeout=3)
            finally:
                writable.set()
                disconnected.set()
            self.assertTrue(exited.is_set())
            self.assertEqual(continued.is_set(), not abort)
            self.assertEqual([json.loads(m["body"])["type"] for m in messages[1:]],
                             ["progress"] if abort else ["progress", "result"])

    async def test_stream_failure_after_headers_is_a_single_sanitized_terminal_event(self):
        output = io.StringIO()
        with redirect_stderr(output), patch("grading_agent.document_ai_service.prepare_parser") as prepare:
            prepare.return_value.parse.side_effect = RuntimeError("private-marker")
            start, end = await self.request("/paper/parse", extra=[(b"accept", b"application/x-ndjson")])
            self.assertEqual(start["status"], 200)
            self.assertFalse(end["more_body"])
            self.assertEqual(json.loads(end["body"])["error"]["error"]["code"], "internal_error")
            self.assertNotIn("private-marker", str(end) + output.getvalue())
            prepare.side_effect = AgentError("invalid_request", "invalid model", status=400)
            start, end = await self.request("/paper/parse", extra=[(b"accept", b"application/x-ndjson")])
            self.assertEqual(start["status"], 400)
            self.assertEqual(json.loads(end["body"])["error"]["code"], "invalid_request")

    async def test_school_managed_service_checks_dependencies_without_claiming_global_availability(self):
        model = FakeModel(ready=False)
        runtime = ModelRuntime(settings(model_base_url="", model_name="", model_version="", model_api_key=""), model)
        self.app = create_app(runtime, service_name="document-ai-service", enable_grading=False, enable_documents=True)
        self.assertTrue(runtime.refresh_readiness())
        start, body = await self.request("/ready", method="GET", no_read=True)
        self.assertEqual(start["status"], 200)
        self.assertEqual(json.loads(body["body"])["model_runtime"], "school_managed")
        with patch.object(runtime, "_dependencies_ready", side_effect=OSError):
            self.assertFalse(runtime.refresh_readiness())
            self.assertEqual((await self.request("/ready", method="GET", no_read=True))[0]["status"], 503)
        self.assertEqual(model.ready_calls, 0)
        runtime.settings = settings()
        self.assertFalse(runtime.refresh_readiness())
        start, body = await self.request("/ready", method="GET", no_read=True)
        self.assertEqual(start["status"], 503)
        self.assertEqual(json.loads(body["body"])["model_runtime"], "unavailable")
        self.assertEqual(model.ready_calls, 1)

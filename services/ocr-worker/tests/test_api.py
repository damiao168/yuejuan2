import hashlib
import io
import json
import re
import unittest
from dataclasses import replace
from datetime import UTC, datetime, timedelta
from unittest.mock import patch
from urllib.error import HTTPError
from urllib.parse import urlsplit

import pytest
from edugrade_worker_runtime import TaskLeaseContext
from ocr_worker.api import (
    PAPER_IMPORT_COMPLETION_TIMEOUT_SECONDS,
    APIError,
    EduGradeClient,
)

LEASE = TaskLeaseContext("runtime-1", "lease-1", "ocr-worker", "worker-1")


class FakeResponse:
    def __init__(self):
        self.headers = {"Content-Type": "application/json"}

    def __enter__(self):
        return self

    def __exit__(self, _exc_type, _exc, _traceback):
        return None

    def read(self, amount=-1):
        return b"{}"[:amount]


def test_failure_callback_keeps_idempotency_and_trace_across_session_refresh() -> None:
    client = EduGradeClient("http://api:8080", "demo", "worker", "test-only", "expired")
    lease = replace(LEASE, trace_id="a" * 32)
    denied = io.BytesIO()
    sends = []

    def send(req, *, timeout):
        headers = {key.lower(): value for key, value in req.header_items()}
        sends.append((req.full_url, headers, req.data))
        if len(sends) == 1:
            raise HTTPError(req.full_url, 401, "Unauthorized", {}, denied)
        body = {"access_token": "refreshed"} if len(sends) == 2 else {}
        response = io.BytesIO(json.dumps(body).encode())
        response.headers = {"Content-Type": "application/json"}
        return response

    with patch("ocr_worker.api._open_request", side_effect=send):
        client.fail_runtime_task(lease, "fixture_error", False, 1)

    before, login, after = sends
    assert denied.closed and login[0].endswith("/auth/token")
    assert "authorization" not in login[1] and "idempotency-key" not in login[1]
    assert before[1]["idempotency-key"] == lease.failure_idempotency_key()
    assert before[1]["x-trace-id"] == lease.trace_id
    assert before[1]["authorization"] == "Bearer expired"
    assert after[1] == {**before[1], "authorization": "Bearer refreshed"}
    assert after[0] == before[0] and after[2] == before[2]


class APITests(unittest.TestCase):
    @patch("ocr_worker.api._open_request", return_value=FakeResponse())
    def test_heartbeat_renews_configured_lease_with_short_timeout(self, urlopen):
        client = EduGradeClient(
            base_url="http://api-gateway:8080",
            tenant_code="demo",
            username="ocr-worker",
            password="test-only",
            token="worker-token",
        )

        progress = {"stage": "text_ocr", "completed": 1, "total": 2}
        client.heartbeat_task(LEASE, 300, 3.0, progress=progress)

        req = urlopen.call_args.args[0]
        payload = json.loads(req.data.decode("utf-8"))
        self.assertEqual(payload["lease_seconds"], 300)
        self.assertEqual(payload["state"], "running")
        self.assertEqual(payload["progress"], progress)
        self.assertEqual(urlopen.call_args.kwargs["timeout"], 3.0)

    def test_download_rejects_cross_origin_url_before_sending_worker_token(self):
        client = EduGradeClient("http://api-gateway:8080", "demo", "worker", "secret", token="worker-token")

        with self.assertRaisesRegex(APIError, "configured API origin") as caught:
            client.download("https://attacker.invalid/collect", LEASE)
        self.assertFalse(caught.exception.retryable)

    def test_download_preserves_invalid_response_vs_transient_transport_boundary(self):
        client = EduGradeClient("http://api-gateway:8080", "demo", "worker", "test-only", token="worker-token")
        for headers, retryable in (({"Content-Digest": "invalid"}, False), ({"Content-Length": "3"}, True)):
            response = FakeResponse()
            response.headers.update(headers)
            with self.subTest(headers=headers), patch("ocr_worker.api._open_request", return_value=response):
                with self.assertRaises(APIError) as caught:
                    client.download("/files/page/download", LEASE)
                self.assertIs(caught.exception.retryable, retryable)

    @patch("ocr_worker.api._open_request", return_value=FakeResponse())
    def test_claimed_task_capability_is_sent_without_caller_selected_tenant(self, urlopen):
        client = EduGradeClient(
            base_url="http://api-gateway:8080",
            tenant_code="platform",
            username="ocr-worker",
            password="test-only",
            token="worker-token",
        )

        client.start_task("task-1", LEASE)

        req = urlopen.call_args.args[0]
        self.assertEqual(req.headers["X-edugrade-worker-task-id"], "runtime-1")
        self.assertEqual(req.headers["X-edugrade-worker-lease-token"], "lease-1")
        self.assertEqual(req.headers["X-edugrade-worker-service"], "ocr-worker")
        self.assertEqual(req.headers["X-edugrade-worker-instance-id"], "worker-1")
        self.assertNotIn("X-edugrade-tenant-id", req.headers)

    @patch("ocr_worker.api._open_request", return_value=FakeResponse())
    def test_paper_import_completion_allows_local_model_processing_budget(self, urlopen):
        client = EduGradeClient(
            base_url="http://api-gateway:8080",
            tenant_code="demo",
            username="ocr-worker",
            password="test-only",
            token="worker-token",
        )

        client.complete_paper_import_ocr("import-1", LEASE, {"blocks": [{"text": "question"}]})

        req = urlopen.call_args.args[0]
        self.assertEqual(json.loads(req.data), {
            "task_id": "runtime-1", "lease_token": "lease-1", "blocks": [{"text": "question"}],
        })
        self.assertEqual(
            urlopen.call_args.kwargs["timeout"],
            PAPER_IMPORT_COMPLETION_TIMEOUT_SECONDS,
        )


@pytest.mark.parametrize("ticket_available", [True, False])
def test_interleaved_leases_stay_bound_to_file_and_terminal_requests(monkeypatch, ticket_available):
    object_origin = "https://objects.invalid"
    monkeypatch.setenv("EDUGRADE_WORKER_OBJECT_ORIGIN", object_origin)
    monkeypatch.delenv("EDUGRADE_WORKER_OBJECT_CA_FILE", raising=False)
    client = EduGradeClient("https://api.invalid", "demo", "worker", "test-only", token="worker-token")
    next_lease = TaskLeaseContext("runtime-2", "lease-2", "ocr-worker", "worker-2", trace_id="e" * 32)
    next_claim = {"id": "runtime-2", "lease_token": "lease-2", "trace_id": next_lease.trace_id}
    file_id = "cab68d6a-4d3c-4775-ae04-d8d41ea23fbe"
    download_path = f"/api/v1/files/{file_id}/download"
    ticket_path = f"/api/v1/internal/worker/files/{file_id}/download-ticket"
    image = b"synthetic-image"
    object_url = f"{object_origin}/file?signature=synthetic"
    gateway_requests = {}
    object_requests = []

    def image_response():
        response = io.BytesIO(image)
        response.status = 200
        response.headers = {"Content-Type": "image/png", "Content-Length": str(len(image))}
        return response

    def gateway_open(req, *, timeout):
        path = urlsplit(req.full_url).path
        gateway_requests[path] = req
        if path == download_path:
            return image_response()
        payload = {}
        if path == ticket_path:
            assert req.get_method() == "POST"
            if not ticket_available:
                body = io.BytesIO(b'{"error":{"code":"file_download_ticket_unavailable"}}')
                raise HTTPError(req.full_url, 501, "unavailable", {"Content-Type": "application/json"}, body)
            payload = {
                "url": object_url,
                "size_bytes": len(image),
                "sha256": hashlib.sha256(image).hexdigest(),
                "expires_at": (datetime.now(UTC) + timedelta(seconds=60)).isoformat(),
            }
        if path.endswith("/claim"):
            payload = {"tasks": [next_claim]}
        if path.endswith("/auth/token"):
            payload = {"access_token": "new-token"}
        response = io.BytesIO(json.dumps(payload).encode())
        response.headers = {"Content-Type": "application/json"}
        if path.endswith("/claim"):
            response.headers["X-Trace-ID"] = "f" * 32
        return response

    def object_open(req, *, timeout):
        object_requests.append(req)
        return image_response()

    monkeypatch.setattr("ocr_worker.api._open_request", gateway_open)
    monkeypatch.setattr(client._file_downloads, "_object_open", object_open)

    # 先让第二个租约发心跳，再下载第一个任务的文件；随后反向交错心跳和第二个终态。
    client.heartbeat_task(LEASE, 300, 3)
    assert client.claim_math_tasks("worker-2", 300) == [next_claim]
    client.heartbeat_task(next_lease, 300, 3)
    assert client.download(download_path, LEASE) == image
    client.heartbeat_task(LEASE, 300, 3)
    client.complete_task("ocr-2", next_lease, {"results": []})
    client.fail_task("ocr-1", LEASE, "download_failed", True)
    client.login()

    def assert_gateway_lease(path, lease):
        headers = {name.lower(): value for name, value in gateway_requests[path].header_items()}
        assert headers["authorization"] == "Bearer worker-token"
        assert headers.get("x-trace-id") == lease.trace_id
        assert {name: value for name, value in headers.items() if name.startswith("x-edugrade-")} == {
            "x-edugrade-worker-task-id": lease.task_id,
            "x-edugrade-worker-lease-token": lease.lease_token,
            "x-edugrade-worker-service": "ocr-worker",
            "x-edugrade-worker-instance-id": lease.worker_id,
        }

    assert_gateway_lease(ticket_path, LEASE)
    if ticket_available:
        assert download_path not in gateway_requests
        assert len(object_requests) == 1
        assert object_requests[0].full_url == object_url
        assert dict(object_requests[0].header_items()) == {"Accept-encoding": "identity"}
    else:
        assert_gateway_lease(download_path, LEASE)
        assert object_requests == []
    for lease in (LEASE, next_lease):
        heartbeat_path = f"/api/v1/internal/worker/tasks/{lease.task_id}/heartbeat"
        assert_gateway_lease(heartbeat_path, lease)
        assert json.loads(gateway_requests[heartbeat_path].data) == {
            "lease_token": lease.lease_token, "worker_service": "ocr-worker", "worker_instance_id": lease.worker_id,
            "state": "running", "progress": {}, "lease_seconds": 300,
        }
    success_path = "/api/v1/ocr-tasks/ocr-2/results"
    failure_path = "/api/v1/ocr-tasks/ocr-1/failure"
    assert_gateway_lease(success_path, next_lease)
    assert_gateway_lease(failure_path, LEASE)
    assert json.loads(gateway_requests[success_path].data) == {
        "runtime_task_id": "runtime-2", "runtime_lease_token": "lease-2", "results": [],
    }
    assert json.loads(gateway_requests[failure_path].data) == {
        "runtime_task_id": "runtime-1", "runtime_lease_token": "lease-1",
        "error_message": "download_failed", "retryable": True,
    }
    assert gateway_requests[failure_path].get_header("Idempotency-key") is None
    claim_headers = gateway_requests["/api/v1/internal/worker/tasks/claim"].headers
    login_headers = gateway_requests["/api/v1/auth/token"].headers
    assert claim_headers["Authorization"] == "Bearer worker-token"
    assert "Authorization" not in login_headers
    assert not any(name.lower().startswith("x-edugrade-") for name in claim_headers | login_headers)


def test_math_and_runtime_failures_keep_their_wire_contracts():
    client = EduGradeClient("http://api-gateway:8080", "demo", "ocr-worker", "test-only", token="worker-token")
    math_failure = {
        "retryable": False, "error_code": "math_symbolic_verification_failed", "error_detail": {}, "duration_ms": 8,
    }
    runtime_failure = {"retryable": True, "error_code": "invalid_runtime_payload", "error_detail": {}, "duration_ms": 16}
    next_claim = replace(LEASE, lease_token="new-lease")
    other_task = replace(LEASE, task_id="other-task")
    runtime_leases = [LEASE, LEASE, next_claim, other_task]

    with patch("ocr_worker.api._open_request", return_value=FakeResponse()) as send:
        client.fail_math_verification_task(LEASE, math_failure)
        for lease in runtime_leases:
            client.fail_runtime_task(lease, "invalid_runtime_payload", True, 16)

    math_request, *runtime_requests = [call.args[0] for call in send.call_args_list]
    assert urlsplit(math_request.full_url).path == "/api/v1/internal/math-verification/tasks/runtime-1/failure"
    assert math_request.get_header("Idempotency-key") is None
    expected = [(math_request, LEASE, math_failure)]
    for req, lease in zip(runtime_requests, runtime_leases, strict=True):
        assert urlsplit(req.full_url).path == f"/api/v1/internal/worker/tasks/{lease.task_id}/failure"
        expected.append((req, lease, runtime_failure))
    for req, lease, failure in expected:
        assert req.get_method() == "POST"
        assert req.get_header("Authorization") == "Bearer worker-token"
        assert json.loads(req.data) == {**failure, "lease_token": lease.lease_token}
        assert all(req.get_header(name.capitalize()) == value for name, value in lease.capability_headers().items())
    retry_keys = [req.get_header("Idempotency-key") for req in runtime_requests]
    assert all(re.fullmatch(r"worker-failure:[0-9a-f]{64}", key) for key in retry_keys)
    assert retry_keys[0] == retry_keys[1]
    assert len({retry_keys[0], *retry_keys[2:]}) == 3


if __name__ == "__main__":
    unittest.main()

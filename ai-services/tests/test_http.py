import base64
import hashlib
import io
import json
import threading
import unittest
from contextlib import nullcontext, redirect_stderr
from dataclasses import replace
from http.client import HTTPConnection
from unittest.mock import patch
from urllib import error as urlerror
from urllib import request as urlrequest

from grading_agent.app import GradingAgentApplication
from grading_agent.server import GradingAgentHTTPServer
from helpers import FakeModel, settings, valid_request


class HTTPTests(unittest.TestCase):
    def setUp(self):
        self.settings = settings()
        self.app = GradingAgentApplication(self.settings, model=FakeModel())
        self.server = GradingAgentHTTPServer(("127.0.0.1", 0), self.app)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()
        self.base_url = f"http://127.0.0.1:{self.server.server_port}"

    def tearDown(self):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=2)

    def test_health_and_readiness(self):
        with urlrequest.urlopen(f"{self.base_url}/health", timeout=2) as response:
            health = json.loads(response.read())
        with urlrequest.urlopen(f"{self.base_url}/ready", timeout=2) as response:
            ready = json.loads(response.read())
        self.assertEqual(health["status"], "healthy")
        self.assertEqual(health["mode"], "governed")
        self.assertEqual(health["capability_profile"], self.settings.capability_profile)
        self.assertEqual(ready["status"], "ready")

        with urlrequest.urlopen(f"{self.base_url}/ready", timeout=2) as response:
            repeated = json.loads(response.read())
        self.assertEqual(repeated["status"], "ready")
        self.assertEqual(self.app.model.ready_calls, 1)

    def test_access_log_matches_response_trace_id_and_redacts_unknown_route(self):
        output = io.StringIO()
        request_id = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
        with redirect_stderr(output):
            request = urlrequest.Request(f"{self.base_url}/ready", headers={"X-Request-ID": request_id})
            with urlrequest.urlopen(request, timeout=2) as response:
                self.assertEqual(response.headers["X-Request-ID"], request_id)
                response.read()

            request = urlrequest.Request(
                f"{self.base_url}/missing?fixture=sensitive-marker",
                headers={"X-Request-ID": "untrusted value", "Authorization": "Bearer fixture-private-token"},
            )
            with self.assertRaises(urlerror.HTTPError) as caught:
                urlrequest.urlopen(request, timeout=2)
            with caught.exception as response:
                self.assertEqual(response.code, 404)
                replacement = response.headers["X-Request-ID"]
                self.assertRegex(replacement, r"^[0-9a-f]{32}$")
                response.read()

            connection = HTTPConnection("127.0.0.1", self.server.server_port, timeout=2)
            try:
                connection.putrequest("GET", "/ready")
                connection.putheader("X-Request-ID", request_id)
                connection.putheader("X-Request-ID", "a082c5e8de474b589613adc2bec87b7b")
                connection.endheaders()
                with connection.getresponse() as response:
                    self.assertEqual(response.status, 200)
                    duplicate_replacement = response.headers["X-Request-ID"]
                    self.assertRegex(duplicate_replacement, r"^[0-9a-f]{32}$")
                    response.read()
            finally:
                connection.close()

        access = [json.loads(line) for line in output.getvalue().splitlines()]
        self.assertEqual(access, [
            {"event": "grading_agent_access", "request_id": request_id, "method": "GET", "route": "/ready", "status": 200},
            {"event": "grading_agent_access", "request_id": replacement, "method": "GET", "route": "unmatched", "status": 404},
            {"event": "grading_agent_access", "request_id": duplicate_replacement, "method": "GET", "route": "/ready", "status": 200},
        ])

    def test_grade_requires_service_auth_and_idempotency(self):
        body = json.dumps(valid_request(), ensure_ascii=False).encode("utf-8")
        unauthorized = urlrequest.Request(
            f"{self.base_url}/grading/grade",
            data=body,
            headers={"Content-Type": "application/json"},
            method="POST",
        )
        with self.assertRaises(urlerror.HTTPError) as caught:
            urlrequest.urlopen(unauthorized, timeout=2)
        self.assertEqual(caught.exception.code, 401)

        grading_request = valid_request()
        authorized = urlrequest.Request(
            f"{self.base_url}/grading/grade",
            data=json.dumps(grading_request, ensure_ascii=False).encode("utf-8"),
            headers={
                "Content-Type": "application/json",
                "Authorization": f"Bearer {self.settings.service_token}",
                "Idempotency-Key": grading_request["request_id"],
            },
            method="POST",
        )
        with urlrequest.urlopen(authorized, timeout=2) as response:
            suggestion = json.loads(response.read())
            replay = response.headers["Idempotent-Replay"]
        self.assertEqual(suggestion["status"], "suggestion")
        self.assertEqual(replay, "false")

    def test_provider_circuit_metrics_are_available_without_model_identity_labels(self):
        with urlrequest.urlopen(f"{self.base_url}/metrics", timeout=2) as response:
            metrics = response.read().decode("ascii")
            self.assertEqual(response.headers.get_content_type(), "text/plain")
        self.assertIn("# TYPE edugrade_model_provider_circuits_open gauge\n", metrics)
        self.assertIn("# TYPE edugrade_model_provider_circuit_rejected_total counter\n", metrics)
        self.assertNotIn("{", metrics)

    def test_current_prompt_requires_auth_and_reports_loaded_content(self):
        request = urlrequest.Request(
            f"{self.base_url}/grading/prompts/current",
            headers={"Authorization": f"Bearer {self.settings.service_token}"},
        )
        with urlrequest.urlopen(request, timeout=2) as response:
            prompt = json.loads(response.read())["prompt"]
        self.assertEqual(prompt["prompt_version"], self.settings.prompt_version)
        self.assertFalse(prompt["mutable_at_runtime"])
        self.assertEqual(len(prompt["bundle_sha256"]), 64)
        component_keys = {item["key"] for item in prompt["components"]}
        self.assertIn("base", component_keys)
        self.assertIn("structured", component_keys)
        self.assertIn("subject.chinese.essay", component_keys)
        self.assertIn("subject.mathematics.calculation", component_keys)
        self.assertIn("role.primary", component_keys)
        self.assertIn("role.arbiter", component_keys)
        self.assertIn("stage.junior", component_keys)
        self.assertIn("stage.senior", component_keys)
        self.assertNotIn("calculation", component_keys)

    def test_paper_parse_can_stream_factual_progress_and_result(self):
        paper = {
            "request_id": "paper-stream-1",
            "subject": "数学",
            "documents": [
                {
                    "source_id": "source-1",
                    "file_asset_id": "file-1",
                    "document_index": 0,
                    "role_hint": "auto",
                    "content": "北师保研分享会\n会议号：120732118\n发起人：任辰红\n最近入会\n参会时长\n回放",
                    "blocks": [],
                }
            ],
        }
        request = urlrequest.Request(
            f"{self.base_url}/paper/parse",
            data=json.dumps(paper, ensure_ascii=False).encode("utf-8"),
            headers={
                "Content-Type": "application/json",
                "Authorization": f"Bearer {self.settings.service_token}",
                "Accept": "application/x-ndjson",
                "X-Request-ID": "018f47ad-9d77-7c71-b1f6-7d5d171ac342",
            },
            method="POST",
        )

        with urlrequest.urlopen(request, timeout=2) as response:
            self.assertIn("application/x-ndjson", response.headers["Content-Type"])
            self.assertEqual(response.headers["X-Request-ID"], "018f47ad-9d77-7c71-b1f6-7d5d171ac342")
            events = [json.loads(line) for line in response if line.strip()]

        self.assertEqual(events[0]["type"], "progress")
        self.assertEqual(events[-1]["type"], "result")
        self.assertEqual(events[-2]["progress"]["route"], "unrelated_guard")
        self.assertEqual(events[-1]["result"]["question_candidates"], [])

    def test_visual_paper_parse_requires_api_and_sends_original_image_to_managed_model(self):
        raw = b"synthetic-paper-page"
        image_base64 = base64.b64encode(raw).decode("ascii")
        paper = {
            "request_id": "paper-vision-1", "subject": "数学",
            "documents": [{"source_id": "source-1", "document_index": 0, "content": "待识别原图"}],
            "visual_pages": [{
                "source_id": "source-1", "document_index": 0, "page_no": 1,
                "media_type": "image/png", "data_base64": image_base64,
                "sha256": hashlib.sha256(raw).hexdigest(),
            }],
        }
        managed_model = {
            "adapter_type": "openai_compatible", "base_url": "https://model.example/v1",
            "api_key": "test-model-api-key", "model_name": "test-vision", "model_version": "test-v1",
        }
        model_result = {
            "documents": [{"id": "source-1", "role": "unknown", "confidence": 0.98}],
            "questions": [], "answers": [], "solutions": [], "rubrics": [], "issues": [],
        }
        provider_result = {"choices": [{
            "finish_reason": "stop", "message": {"role": "assistant", "content": json.dumps(model_result)},
        }]}
        headers = {
            "Content-Type": "application/json", "Authorization": f"Bearer {self.settings.service_token}",
            "Accept": "application/x-ndjson",
        }
        with (
            patch.object(self.app, "settings", replace(self.settings, model_base_url="")),
            patch("grading_agent.managed_model.public_json_transport", return_value=provider_result) as transport,
        ):
            # 同一页先验证缺少配置的失败，再验证配置后走真实适配器的图片请求格式。
            for configured in (False, True):
                with self.subTest(configured=configured):
                    if configured:
                        paper["managed_model"] = managed_model
                    request = urlrequest.Request(
                        f"{self.base_url}/paper/parse", data=json.dumps(paper).encode("utf-8"),
                        headers=headers, method="POST",
                    )
                    with urlrequest.urlopen(request, timeout=2) as response:
                        event = [json.loads(line) for line in response][-1]
                    if configured:
                        self.assertEqual(event["type"], "result")
                        transport.assert_called_once()
                        url, body, _, _ = transport.call_args.args
                        self.assertEqual(url, "https://model.example/v1/chat/completions")
                        self.assertEqual(body["messages"][1]["content"][-1]["image_url"]["url"],
                                         f"data:image/png;base64,{image_base64}")
                    else:
                        self.assertEqual(event["type"], "error")
                        self.assertEqual(event["error"]["status"], 503)
                        self.assertEqual(event["error"]["error"]["code"], "paper_vision_model_required")
                        transport.assert_not_called()
        self.assertEqual(self.app.model.calls, [])

    def test_math_rubric_draft_is_authenticated_and_review_only(self):
        class DraftModel:
            def session(self, _request_id):
                return nullcontext()

            def request_structured(self, _request_id, _messages, _schema, _name):
                return {"points": [{"description": "正确求解", "suggested_score": None,
                                    "evidence_step_ids": ["step-1"], "review_note": "待核对"}]}

        payload = {
            "request_id": "rubric-draft-0001", "subject": "数学",
            "question_candidate": {"question_no_normalized": "15", "question_type": "calculation", "stem": "解方程", "score": None},
            "answer_candidate": {"standard_answer": "x=2"},
            "solution_candidate": {"candidate_id": "s15", "question_no_normalized": "15",
                                   "steps": [{"step_no": 1, "content": "移项后得到 x=2"}],
                                   "source_refs": [{"source_id": "source-1", "block_id": "solution-15"}]},
        }
        body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        request = urlrequest.Request(
            f"{self.base_url}/paper/rubric-draft", data=body,
            headers={"Content-Type": "application/json", "Authorization": f"Bearer {self.settings.service_token}"},
            method="POST",
        )
        with (
            patch("grading_agent.document_ai_service.paper_model", return_value=DraftModel()),
            urlrequest.urlopen(request, timeout=2) as response,
        ):
            result = json.loads(response.read())
        draft = result["suggested_rubric_candidates"][0]
        self.assertEqual(draft["status"], "review_required")
        self.assertIsNone(draft["max_score"])
        self.assertIsNone(draft["points"][0]["suggested_score"])
        self.assertNotIn("rubric_candidates", result)

    def test_ocr_vision_route_requires_service_authentication(self):
        body = b'{"request_id":"ocr-auth-1","operation":"text"}'
        for authorized, expected in ((False, 401), (True, 503)):
            with self.subTest(authorized=authorized):
                headers = {"Content-Type": "application/json"}
                if authorized:
                    headers["Authorization"] = f"Bearer {self.settings.service_token}"
                request = urlrequest.Request(f"{self.base_url}/internal/ocr-vision", data=body, headers=headers)
                with self.assertRaises(urlerror.HTTPError) as raised:
                    urlrequest.urlopen(request, timeout=2)
                self.assertEqual(raised.exception.code, expected)
        self.assertEqual(self.app.model.calls, [])


if __name__ == "__main__":
    unittest.main()

"""用共享合成样本约束 Go 发出的 v3 评分和探测请求及 Python 的真实 HTTP 响应。"""

import copy
import json
import tempfile
import threading
import unittest
from contextlib import contextmanager
from dataclasses import replace
from http.client import HTTPConnection
from pathlib import Path
from unittest.mock import patch

from grading_agent.app import GradingAgentApplication
from grading_agent.image_protocol import (
    COMPARE_PREFIX_PROMPT,
    COMPARE_PROMPT,
    OBSERVATION_PROMPT_VERSIONS,
    OBSERVE_PROMPT,
    ImageGradingApplication,
)
from grading_agent.server import GradingAgentHTTPServer
from helpers import ROOT, FakeModel, settings
from jsonschema import Draft202012Validator
from referencing import Registry, Resource
from test_image_protocol import StructuredModel

CONTRACT_ROOT = ROOT / "contracts" / "grading-agent"


def load_contract(name):
    return json.loads((CONTRACT_ROOT / name).read_text(encoding="utf-8"))


class ImageContractHTTPTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.metadata = load_contract("v3/contract.json")
        cls.operation = cls.metadata["operations"][cls.operation_name]
        cls.request_schema = load_contract("v3/" + cls.operation["request_schema"])
        cls.response_schema = load_contract("v3/" + cls.operation["response_schema"])
        registry = Registry()
        for path in [CONTRACT_ROOT / "v2" / "response.schema.json", *sorted((CONTRACT_ROOT / "v3").glob("*.schema.json"))]:
            schema = json.loads(path.read_text(encoding="utf-8"))
            Draft202012Validator.check_schema(schema)
            registry = registry.with_resource(schema["$id"], Resource.from_contents(schema))
        cls.request_validator = Draft202012Validator(cls.request_schema, registry=registry)
        cls.response_validator = Draft202012Validator(cls.response_schema, registry=registry)

    def fixtures(self):
        return (load_contract("v3/" + self.operation["request_fixture"]),
                load_contract("v3/" + self.operation["response_fixture"]))

    @contextmanager
    def http_server(self, model):
        config = settings()
        application = GradingAgentApplication(config, model=FakeModel())
        with (
            patch("grading_agent.image_protocol.create_managed_model", return_value=model),
            GradingAgentHTTPServer(("127.0.0.1", 0), application) as server,
        ):
            thread = threading.Thread(target=server.serve_forever, daemon=True)
            thread.start()
            connection = HTTPConnection("127.0.0.1", server.server_port, timeout=5)

            def send(payload, *, authenticate=True, key=None):
                headers = {"Content-Type": "application/json",
                           self.operation["idempotency_header"]: payload["request_id"] if key is None else key}
                if authenticate:
                    headers["Authorization"] = f"Bearer {config.service_token}"
                connection.request(self.operation["method"], self.operation["path"], json.dumps(payload), headers)
                with connection.getresponse() as response:
                    return response.status, json.loads(response.read()), response.getheader(self.operation.get("replay_header", "Idempotent-Replay"))

            try:
                yield send
            finally:
                connection.close()
                server.shutdown()
                thread.join(timeout=2)


class ImageGradingContractTests(ImageContractHTTPTest):
    operation_name = "grade"

    def test_schemas_cover_real_gateway_fields_and_supported_versions(self):
        request, response = self.fixtures()
        self.request_validator.validate(request)
        self.response_validator.validate(response)
        self.assertEqual(set(self.response_schema["properties"]["prompt_version"]["enum"]), {COMPARE_PROMPT, COMPARE_PREFIX_PROMPT})
        self.assertEqual(set(self.response_schema["$defs"]["observation"]["properties"]["prompt_version"]["enum"]), OBSERVATION_PROMPT_VERSIONS)
        for name, value in self.metadata["operations"]["observe"].items():
            self.assertEqual(self.metadata[name], value)

        for prompt in OBSERVATION_PROMPT_VERSIONS:
            for role in ("single", "primary_a", "primary_b", "arbiter"):
                with self.subTest(observation_prompt=prompt, role=role):
                    variant = copy.deepcopy(request)
                    variant["observation"]["prompt_version"] = prompt
                    variant["agent_role"] = role
                    self.request_validator.validate(variant)
        optional = copy.deepcopy(request)
        for name in ("observation", "observation_source_binding", "frozen_reference", "agent_role"):
            optional.pop(name)
        optional.update(input_mode="image", answer_text=" \n")
        optional["rubric"]["deductions"] = []
        optional["rubric"]["examples"] = []
        self.request_validator.validate(optional)
        nullable = copy.deepcopy(request)
        nullable["frozen_reference"].update(standard_answer=None, equivalent_answers=None, solution_steps=None, source="", snapshot_hash="")
        self.request_validator.validate(nullable)

        for field, value in (("suggested_score", 3), ("needs_human_review", False)):
            self.assertFalse(self.response_validator.is_valid(dict(response, **{field: value})))
        for change in ({"input_mode": "text"}, {"input_mode": "image"}, {"agent_role": "primary"}):
            self.assertFalse(self.request_validator.is_valid(dict(request, **change)))
        no_evidence = copy.deepcopy(response)
        no_evidence["judgments"][0]["evidence_ids"] = []
        self.assertFalse(self.response_validator.is_valid(no_evidence))

    def test_grade_http_preserves_saved_observation_and_replays_without_model_call(self):
        request, expected = self.fixtures()
        comparison = {key: expected[key] for key in ("judgments", "student_feedback", "teacher_note")}
        model = StructuredModel([comparison])
        # B 角色使用不同模型，仍须保留 A 角色保存的学生事实，不能重新观察或改写来源绑定。
        self.assertNotEqual(request["observation"]["model_binding"], ImageGradingApplication._model_binding(request["managed_model"]))
        with self.http_server(model) as send:
            status, actual, replayed = send(request)
            self.assertEqual((status, replayed), (200, "false"))
            self.response_validator.validate(actual)
            actual["telemetry"]["elapsed_ms"] = expected["telemetry"]["elapsed_ms"]
            self.assertEqual(actual, expected)
            status, replay, replayed = send(request)
            self.assertEqual((status, replayed), (200, "true"))
            replay["telemetry"]["elapsed_ms"] = expected["telemetry"]["elapsed_ms"]
            self.assertEqual(replay, expected)
            changed = copy.deepcopy(request)
            changed["rubric"]["version"] = "changed-rubric"
            status, error, _ = send(changed)
            self.assertEqual((status, error["error"]["code"]), (409, "idempotency_conflict"))
        self.assertEqual([name for name, _ in model.calls], ["image_transport_probe_v3", "frozen_rubric_comparison_v3_prefix_v1"])
        facts = json.loads(model.calls[-1][1][1]["content"][0]["text"])
        self.assertEqual(facts["review_role"], "primary_b")
        self.assertEqual(facts["frozen_rubric"], request["rubric"])
        self.assertEqual(facts["frozen_reference"], request["frozen_reference"])

    def test_grade_http_can_observe_first_with_legacy_comparison_prompt(self):
        request, expected = self.fixtures()
        for name in ("observation", "observation_source_binding", "frozen_reference", "agent_role"):
            request.pop(name)
        request.update(input_mode="image", answer_text=" ")
        request["model_policy"]["prompt_version"] = COMPARE_PROMPT
        expected["prompt_version"] = COMPARE_PROMPT
        expected["observation"].update(prompt_version=OBSERVE_PROMPT, model_binding=ImageGradingApplication._model_binding(request["managed_model"]))
        comparison = {key: expected[key] for key in ("judgments", "student_feedback", "teacher_note")}
        model = StructuredModel([{"members": expected["observation"]["members"]}, comparison])
        expected["telemetry"]["attempts"] = 2
        expected["telemetry"]["usage"] = {"input_tokens": 6, "output_tokens": 4, "total_tokens": 10}
        expected["telemetry"]["execution_diagnostics"].update(attempts=2, provider_request_count=2, usage=expected["telemetry"]["usage"])
        self.request_validator.validate(request)
        with self.http_server(model) as send:
            status, actual, _ = send(request)
        self.assertEqual(status, 200)
        self.response_validator.validate(actual)
        actual["telemetry"]["elapsed_ms"] = expected["telemetry"]["elapsed_ms"]
        self.assertEqual(actual, expected)
        self.assertEqual([name for name, _ in model.calls], ["image_transport_probe_v3", "student_observation_v3", "frozen_rubric_comparison_v3"])
        observe_facts = json.loads(model.calls[1][1][1]["content"][0]["text"])
        self.assertEqual(set(observe_facts), {"members", "student_text", "task"})

    def test_grade_http_rejects_unsupported_rubric_and_stale_observation(self):
        request, _ = self.fixtures()
        cases = {}
        cases["deductions"] = copy.deepcopy(request)
        cases["deductions"]["rubric"]["deductions"] = [{"score": 1}]
        cases["missing_rubric"] = copy.deepcopy(request)
        cases["missing_rubric"].pop("rubric")
        cases["unsupported_prompt"] = copy.deepcopy(request)
        cases["unsupported_prompt"]["model_policy"]["prompt_version"] = "unknown-comparison"
        cases["stale_crop"] = copy.deepcopy(request)
        cases["stale_crop"]["observation"]["crop_sha256"] = "0" * 64
        cases["changed_source"] = copy.deepcopy(request)
        cases["changed_source"]["observation_source_binding"] = "0" * 64
        model = StructuredModel()
        with self.http_server(model) as send:
            for name, invalid in cases.items():
                with self.subTest(name=name):
                    invalid["request_id"] = "grade-invalid-" + name
                    status, error, _ = send(invalid)
                    self.assertEqual((status, error["error"]["code"]), (400, "invalid_request"))
                    self.assertEqual(error["schema_version"], self.metadata["schema_version"])
                    if name not in {"stale_crop", "changed_source"}:
                        self.assertFalse(self.request_validator.is_valid(invalid))
        self.assertEqual([name for name, _ in model.calls], ["image_transport_probe_v3"])

    def test_grade_http_rejects_teacher_evidence_and_caches_failed_comparison(self):
        request, expected = self.fixtures()
        comparison = {key: copy.deepcopy(expected[key]) for key in ("judgments", "student_feedback", "teacher_note")}
        comparison["judgments"][0]["evidence_ids"] = ["teacher-reference"]
        model = StructuredModel([comparison])
        with self.http_server(model) as send:
            for _ in range(2):
                status, error, _ = send(request)
                self.assertEqual((status, error["error"]["code"]), (502, "model_output_invalid"))
                self.assertEqual(error["schema_version"], self.metadata["schema_version"])
        self.assertEqual([name for name, _ in model.calls], ["image_transport_probe_v3", "frozen_rubric_comparison_v3_prefix_v1"])


class ImageProbeContractTests(ImageContractHTTPTest):
    operation_name = "probe"

    def test_probe_http_matches_shared_active_and_status_only_fixtures(self):
        request, active = self.fixtures()
        status_only = dict(request, status_only=True)
        not_checked = load_contract("v3/" + self.operation["status_response_fixture"])
        for payload in (request, status_only):
            self.request_validator.validate(payload)
        model = StructuredModel()

        with self.http_server(model) as send:
            # 先读取能力状态，再用同一请求标识主动探测。只读请求不能占用探测身份或触发推理。
            status, actual, replayed = send(status_only)
            self.assertEqual((status, actual, replayed), (200, not_checked, "true"))
            self.response_validator.validate(actual)
            self.assertEqual(model.calls, [])

            status, actual, replayed = send(request)
            self.assertEqual((status, actual, replayed), (200, active, "false"))
            self.response_validator.validate(actual)

            # 省略 status_only 仍兼容旧调用；命中缓存的主动响应保留原模型用量。
            compatible = dict(request)
            compatible.pop("status_only")
            self.request_validator.validate(compatible)
            status, actual, replayed = send(compatible)
            cached_active = dict(active, cache_hit=True)
            cached_active.pop("vision_probe_reason")
            self.assertEqual((status, actual, replayed), (200, cached_active, "true"))
            self.response_validator.validate(actual)

            status, actual, replayed = send(status_only)
            passed = dict(not_checked, vision_probe_status="passed", vision_probe_reason="", cache_hit=True,
                          capability=dict(not_checked["capability"], visual_supported=True))
            self.assertEqual((status, actual, replayed), (200, passed, "true"))
            self.response_validator.validate(actual)

            changed_model = dict(request["managed_model"], config_revision="probe-selection-v2")
            status, error, _ = send(dict(request, managed_model=changed_model))
            self.assertEqual((status, error["error"]["code"]), (409, "idempotency_conflict"))
            self.assertEqual((error["schema_version"], error["request_id"]), (self.metadata["schema_version"], request["request_id"]))

        self.assertEqual([name for name, _ in model.calls], ["image_transport_probe_v3"])

    def test_probe_http_rejects_bad_identity_or_payload_before_vendor_dispatch(self):
        request, _ = self.fixtures()
        model = StructuredModel()
        with self.http_server(model) as send:
            for payload, headers, want_status, want_code in (
                (request, {"authenticate": False}, 401, "unauthorized"),
                (request, {"key": ""}, 400, "invalid_request"),
                (request, {"key": "another-request"}, 400, "invalid_request"),
                (dict(request, status_only="true"), {}, 400, "invalid_request"),
                (dict(request, schema_version=self.metadata["schema_version"]), {}, 400, "invalid_request"),
                (dict(request, student_image={"data": "synthetic-test-input"}), {}, 400, "invalid_request"),
                (dict(request, managed_model=dict(request["managed_model"], config_revision="")), {}, 400, "invalid_request"),
            ):
                with self.subTest(case=want_code, fields=list(payload), headers=headers):
                    if payload != request:
                        self.assertFalse(self.request_validator.is_valid(payload))
                    status, error, _ = send(payload, **headers)
                    self.assertEqual((status, error["error"]["code"]), (want_status, want_code))
                    self.assertEqual(error["schema_version"], self.metadata["schema_version"])
                    self.assertNotIn(request["managed_model"]["api_key"], json.dumps(error))
        self.assertEqual(model.calls, [])

    def test_probe_http_reports_cached_failure_without_dispatching_again(self):
        class WrongColorModel(StructuredModel):
            def request_structured(self, request_id, messages, schema, name):
                correct = super().request_structured(request_id, messages, schema, name)["colors"]
                return {"colors": ["green" if color == "red" else "red" for color in correct]}

        request, _ = self.fixtures()
        expected = load_contract("v3/" + self.operation["status_response_fixture"])
        expected.update(vision_probe_status="failed", vision_probe_reason="visual_model_unavailable", cache_hit=True)
        model = WrongColorModel()
        with self.http_server(model) as send:
            status, error, _ = send(request)
            self.assertEqual((status, error["error"]["code"]), (422, "visual_model_unavailable"))
            status, actual, replayed = send(dict(request, status_only=True))
            self.assertEqual((status, actual, replayed), (200, expected, "true"))
            self.response_validator.validate(actual)
        self.assertEqual(len(model.calls), 1)

    def test_missing_probe_schema_aborts_http_startup_before_binding(self):
        application = GradingAgentApplication(settings(), model=FakeModel())
        with tempfile.TemporaryDirectory() as directory, patch("grading_agent.server.socket.create_server") as bind:
            application.settings = replace(application.settings, contract_root=str(Path(directory) / "v1"))
            with self.assertRaisesRegex(FileNotFoundError, r"probe\.request\.schema\.json"):
                GradingAgentHTTPServer(("127.0.0.1", 0), application)
            bind.assert_not_called()


if __name__ == "__main__":
    unittest.main()

"""用发布的契约和实际 ASGI 入口核对派发、回执和失败边界。"""

import base64
import copy
import hashlib
import json
import shutil
import unittest
from unittest.mock import patch

import pytest
from grading_agent.app import GradingAgentApplication
from grading_agent.asgi import create_app
from grading_agent.contract import validate_request, validate_suggestion
from grading_agent.contract_v2 import (
    compute_media_binding_hash,
    validate_request_v2,
    validate_response_v2,
)
from grading_agent.errors import AgentError
from grading_agent.grading_schemas import load_schemas
from helpers import ROOT, FakeModel, settings, valid_request
from test_math_v2_production import FakeStructuredMathModel, valid_math_v2_request

CONTRACTS = ROOT / "contracts" / "grading-agent"


def fixture(name):
    return json.loads((CONTRACTS / name).read_bytes())


def test_contracts_are_cached_and_local_references_are_checked_at_startup(tmp_path):
    root = tmp_path / "contracts"
    shutil.copytree(CONTRACTS, root)
    cached = load_schemas(CONTRACTS / "v1")
    assert load_schemas(CONTRACTS / "v1") is cached
    assert cached["v2/request"].is_valid(fixture("v2/fixtures/valid-request.json"))
    path = root / "v3/request.schema.json"
    schema = json.loads(path.read_bytes())
    schema["properties"]["managed_model"] = {"$ref": "https://missing.invalid/config.json"}
    path.write_text(json.dumps(schema), encoding="utf-8")
    with (
        patch("socket.getaddrinfo", side_effect=AssertionError("unexpected DNS lookup")),
        pytest.raises(ValueError, match="unresolved grading schema reference"),
    ):
        load_schemas(str(root / "v1"))


@pytest.mark.parametrize("version", ["v1", "v2"])
def test_bad_scoring_note_is_rejected_before_grading(version):
    request = fixture(f"{version}/fixtures/valid-request.json")
    request["rubric"]["scoring_notes"] = [{"private": "sensitive-test-marker"}]
    validate = validate_request if version == "v1" else validate_request_v2
    with pytest.raises(AgentError) as caught:
        validate(request)
    assert (caught.value.code, caught.value.status) == ("invalid_request", 400)
    assert caught.value.request_id == request["request_id"]
    assert "sensitive-test-marker" not in str(caught.value)


@pytest.mark.parametrize("version", ["v1", "v2"])
def test_unexpected_telemetry_cannot_be_delivered_as_a_valid_suggestion(version):
    request = fixture(f"{version}/fixtures/valid-request.json")
    response = fixture(f"{version}/fixtures/valid-response.json")
    response["telemetry"]["private"] = "sensitive-test-marker"
    validate = validate_suggestion if version == "v1" else validate_response_v2
    with pytest.raises(AgentError) as caught:
        validate(response, request)
    assert (caught.value.code, caught.value.status) == ("model_output_invalid", 502)
    assert "sensitive-test-marker" not in str(caught.value)


def test_v2_configured_response_contract_stores_failure_instead_of_invalid_success(tmp_path):
    root = tmp_path / "release"
    shutil.copytree(CONTRACTS, root)
    schema = fixture("v2/response.schema.json")
    schema["properties"]["model_version"] = {"const": "different-release"}
    (root / "v2/response.schema.json").write_text(json.dumps(schema), encoding="utf-8")
    model = FakeStructuredMathModel()
    app = GradingAgentApplication(settings(contract_root=str(root / "v1")), model=model, logger=lambda _: None)
    payload = valid_math_v2_request()
    # 第二次只能重放失败，既不能返回非法建议，也不能再次付费。
    failures = []
    for _ in range(2):
        with pytest.raises(AgentError) as caught:
            app.grade_v2(payload, payload["request_id"], body_size=len(json.dumps(payload).encode()))
        failure = caught.value
        assert (failure.code, failure.status, failure.retryable) == ("model_output_invalid", 502, False)
        assert failure.request_id == payload["request_id"]
        failures.append(failure.payload("grading-agent-v2"))
    assert failures[0] == failures[1]
    assert sum(call[0] == "request_structured" for call in model.calls) == 1


def test_media_precision_follows_decimal_binding_units():
    request = fixture("v2/fixtures/valid-request.json")
    media = request["media_evidence"]
    media["normalized_bbox"].update(x=0.1, y=0.3, width=0.199999, height=0.4)
    media["binding_hash"] = compute_media_binding_hash(request)
    assert validate_request_v2(request) is request
    media["normalized_bbox"]["width"] = 0.1999991
    with pytest.raises(AgentError) as caught:
        validate_request_v2(request)
    assert caught.value.code == "invalid_request"


def test_v2_rejects_bad_header_length_even_with_matching_digests():
    request = fixture("v2/fixtures/valid-request.json")
    media = request["media_evidence"]
    raw = bytearray(base64.b64decode(media["data_base64"]))
    raw[8:12] = (12).to_bytes(4, "big")
    media.update(data_base64=base64.b64encode(raw).decode(), sha256=hashlib.sha256(raw).hexdigest())
    media["binding_hash"] = compute_media_binding_hash(request)
    with pytest.raises(AgentError, match="not a PNG") as caught:
        validate_request_v2(request)
    assert caught.value.code == "invalid_request"


@pytest.mark.parametrize("field,value", [
    ("subject", ["mathematics"]), ("question_type", {}), ("agent_role", []),
    ("answer_text", "   "), ("request_id", " a12345 "), ("max_score", True),
    ("ocr_confidence", float("nan")), ("ocr_confidence", 10**350),
])
def test_bad_request_fields_have_stable_client_error(field, value):
    payload = valid_request()
    payload[field] = value
    with pytest.raises(AgentError) as caught:
        validate_request(payload)
    assert (caught.value.code, caught.value.status) == ("invalid_request", 400)


class GradingSchemaBoundaryTests(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        self.runtime = GradingAgentApplication(settings(), model=FakeModel())
        self.asgi = create_app(self.runtime, service_name="grading-agent", enable_grading=True, enable_documents=False)

    async def send(self, path, payload, key):
        body = json.dumps(payload).encode()
        headers = [
            (b"authorization", f"Bearer {self.runtime.settings.service_token}".encode()),
            (b"content-length", str(len(body)).encode()), (b"content-type", b"application/json"),
            (b"idempotency-key", key.encode()),
        ]
        scope = {"type": "http", "path": path, "method": "POST", "headers": headers, "query_string": b""}
        messages = []

        async def receive():
            return {"type": "http.request", "body": body, "more_body": False}

        async def send(message):
            messages.append(message)

        await self.asgi(scope, receive, send)
        assert len(messages) == 2
        return messages[0]["status"], json.loads(messages[1]["body"])

    async def test_v3_schema_rejects_unknown_or_invalid_fields_before_probing(self):
        for name, path in (("observe", "/grading/observe-image-v3"), ("grade", "/grading/grade-image-v3")):
            original = fixture(f"v3/fixtures/{name}-request.json")
            for field in ("extra", "base_url", "model_policy"):
                request = copy.deepcopy(original)
                if field == "base_url":
                    request["managed_model"]["base_url"] = 42
                elif field == "model_policy":
                    request["model_policy"].pop("prompt_version")
                else:
                    request["private-marker"] = "private-value"
                with self.subTest(operation=name, field=field), patch.object(self.runtime.image_v3, "execute") as execute:
                    status, response = await self.send(path, request, request["request_id"])
                    execute.assert_not_called()
                    self.assertEqual(status, 400)
                    self.assertEqual(response["request_id"], request["request_id"])
                    self.assertEqual(response["schema_version"], "grading-image-v3")
                    self.assertEqual(response["error"]["code"], "invalid_request")
                    self.assertFalse(response["error"]["retryable"])
                    self.assertNotIn("private-", json.dumps(response))
                    self.assertNotIn(original["managed_model"]["api_key"], json.dumps(response))

    async def test_stale_receipt_never_delivers_mismatched_results(self):
        for version, operation, path, owner, method in (
            ("v1", "valid", "/grading/grade", self.runtime, "grade"),
            ("v2", "valid", "/grading/grade-v2", self.runtime, "grade_v2"),
            ("v3", "grade", "/grading/grade-image-v3", self.runtime.image_v3, "execute"),
        ):
            request = fixture(f"{version}/fixtures/{operation}-request.json")
            previous = fixture(f"{version}/fixtures/{operation}-response.json")
            previous["request_id"] = "different-identity"
            with self.subTest(version=version), patch.object(owner, method, return_value=(previous, True)) as call:
                status, response = await self.send(path, request, request["request_id"])
                call.assert_called_once()
                self.assertEqual(status, 502)
                self.assertEqual(response["request_id"], request["request_id"])
                self.assertEqual(response["error"]["code"], "model_output_invalid")
                self.assertNotIn("different-identity", json.dumps(response))

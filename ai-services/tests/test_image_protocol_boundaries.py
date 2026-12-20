"""直接调用图像评分应用，检验 HTTP 之外的派发顺序和回执内容。"""

import base64
import hashlib
import struct
from unittest.mock import patch

import pytest
from grading_agent.errors import AgentError
from grading_agent.image_protocol import ImageGradingApplication, validate_observation
from helpers import settings
from test_grading_receipts import ReceiptStorage, image_replica
from test_image_protocol import CONFIG, StructuredModel, comparison, member
from test_image_protocol import request as image_request


@pytest.mark.parametrize("extra", [
    {"status_only": "true"}, {"status_only": 1}, {"status_only": None}, {"student_image": {}},
])
def test_direct_probe_rejects_non_boolean_status_or_student_data_before_dispatch(extra):
    storage = ReceiptStorage()
    app = image_replica(storage)
    key = "direct-probe"
    with patch("grading_agent.image_protocol.create_managed_model") as create, pytest.raises(AgentError) as error:
        app.probe({"request_id": key, "managed_model": CONFIG, **extra}, key)
    assert (error.value.status, error.value.code, error.value.request_id) == (400, "invalid_request", key)
    create.assert_not_called()
    assert storage.data == {}


@pytest.mark.parametrize("change", [
    {"base_url": 12}, {"base_url": "http://fixture.invalid/v1"}, {"adapter_type": "dashscope_native"},
    {"config_revision": []}, {"provider_key": " "}, {"api_key": "short"}, {"capability_revision": ""},
])
def test_invalid_model_configuration_cannot_read_or_populate_capability_cache(change):
    storage = ReceiptStorage()
    app = image_replica(storage)
    payload = image_request()
    key = payload["request_id"]
    config = payload["managed_model"] = {**CONFIG, **change}
    with (
        patch("grading_agent.image_protocol.create_managed_model") as create,
        patch.object(storage, "get", wraps=storage.get) as read,
    ):
        for status_only in (True, False):
            with pytest.raises(AgentError) as error:
                app.probe({"request_id": key, "managed_model": config, "status_only": status_only}, key)
            assert (error.value.status, error.value.code) == (400, "invalid_request")
        with pytest.raises(AgentError) as error:
            app.execute(payload, key, "observe")
        assert (error.value.status, error.value.code) == (400, "invalid_request")
    create.assert_not_called()
    read.assert_not_called()
    assert storage.data == {}


def test_student_text_cannot_replace_the_crop_referenced_by_an_observation():
    payload = image_request()
    del payload["student_image"]
    payload.update(input_mode="text", answer_text="合成作答")
    app = ImageGradingApplication(settings(), object())
    with patch("grading_agent.image_protocol.create_managed_model") as create, pytest.raises(AgentError) as error:
        app.execute(payload, payload["request_id"], "observe")
    assert (error.value.status, error.value.code) == (400, "invalid_request")
    create.assert_not_called()


@pytest.mark.parametrize(("offset", "value"), [(8, 12), (16, 0), (20, 0), (16, 125_001)])
def test_invalid_png_header_is_rejected_before_the_capability_probe(offset, value):
    # 合成图高 96 像素。同步更新 SHA-256，排除因为摘要不符而提前拒绝的情况。
    payload = image_request()
    image = payload["student_image"]
    raw = bytearray(base64.b64decode(image["data"]))
    struct.pack_into(">I", raw, offset, value)
    image.update(data=base64.b64encode(raw).decode(), sha256=hashlib.sha256(raw).hexdigest())
    app = ImageGradingApplication(settings(), object())
    with patch("grading_agent.image_protocol.create_managed_model") as create, pytest.raises(AgentError) as error:
        app.execute(payload, payload["request_id"], "observe")
    assert (error.value.status, error.value.code) == (400, "invalid_request")
    create.assert_not_called()


@pytest.mark.parametrize("axis", [0, 1])
def test_crop_rounding_allowance_applies_to_far_edge_only(axis):
    observed = {"members": [member()]}
    bbox = observed["members"][0]["evidence"][0]["bbox"]
    bbox[axis], bbox[axis + 2] = .999999, .000002
    validate_observation(observed, image_request())
    bbox[axis], bbox[axis + 2] = 1, .000001
    with pytest.raises(AgentError) as error:
        validate_observation(observed, image_request())
    assert (error.value.status, error.value.code) == (502, "model_output_invalid")


@pytest.mark.parametrize("duplicate", [True, False])
def test_student_evidence_can_be_shared_between_criteria_but_not_repeated_within_one(duplicate):
    app = ImageGradingApplication(settings(), object())
    payload = image_request()
    payload["rubric"] = {"version": "v1", "points": [{"id": "p1", "score": 1}, {"id": "p2", "score": 1}]}
    output = comparison()
    output["judgments"].append({**comparison()["judgments"][0], "criterion_id": "p2"})
    if duplicate:
        output["judgments"][0]["evidence_ids"].append("student-q1")
    model = StructuredModel([{"members": [member()]}, output])
    with patch("grading_agent.image_protocol.create_managed_model", return_value=model):
        for replay in (False, True):
            if duplicate:
                with pytest.raises(AgentError, match="criterion evidence") as error:
                    app.execute(payload, payload["request_id"], "grade")
                assert (error.value.status, error.value.code) == (502, "model_output_invalid")
            else:
                result, replayed = app.execute(payload, payload["request_id"], "grade")
                assert replayed is replay and result["judgments"] == output["judgments"]
    assert [name for name, _ in model.calls] == [
        "image_transport_probe_v3", "student_observation_v3", "frozen_rubric_comparison_v3",
    ]


def test_correct_probe_colors_with_invalid_telemetry_cannot_release_student_images():
    storage = ReceiptStorage()
    payload = image_request()
    model = StructuredModel()
    with (
        patch("grading_agent.image_protocol.create_managed_model", return_value=model),
        patch.object(model, "last_usage", return_value={"input_tokens": -1}),
    ):
        with pytest.raises(AgentError) as error:
            image_replica(storage).probe({"request_id": "bad-probe", "managed_model": CONFIG}, "bad-probe")
        assert (error.value.status, error.value.code) == (422, "visual_model_unavailable")
        with pytest.raises(AgentError) as error:
            image_replica(storage).execute(payload, payload["request_id"], "observe")
        assert error.value.code == "visual_model_unavailable"
    assert [name for name, _ in model.calls] == ["image_transport_probe_v3"]


@pytest.mark.parametrize("operation", ["observe", "grade"])
def test_invalid_success_envelope_replays_only_the_failure_across_replicas(operation):
    # 观察和判据合法，但执行诊断给出负数输出上限。第二个副本应重放失败，不能把旧结果当成功或重发。
    storage = ReceiptStorage()
    payload = image_request()
    if operation == "grade":
        payload["rubric"] = {"version": "v1", "points": [{"id": "p1", "score": 1}]}
    model = StructuredModel([{"members": [member()]}, comparison()])
    with patch("grading_agent.image_protocol.create_managed_model", return_value=model):
        image_replica(storage).probe({"request_id": "good-probe", "managed_model": CONFIG}, "good-probe")
        invalid = {**model.last_execution_diagnostics(), "output_token_limit": -1}
        with patch.object(model, "last_execution_diagnostics", return_value=invalid):
            for _ in range(2):
                with pytest.raises(AgentError) as error:
                    image_replica(storage).execute(payload, payload["request_id"], operation)
                assert (error.value.status, error.value.code) == (502, "model_output_invalid")
                assert error.value.execution_diagnostics["failure_kind"] == "schema_invalid"
                assert error.value.execution_diagnostics["provider_request_count"] == (1 if operation == "observe" else 2)
    assert len(model.calls) == (2 if operation == "observe" else 3)

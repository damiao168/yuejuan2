import base64
import io
import json
from unittest.mock import patch

import pytest
from grading_agent.errors import AgentError
from grading_agent.ocr_vision import recognize_ocr_vision
from helpers import settings
from PIL import Image


def payload(operation, image_format="PNG"):
    image = io.BytesIO()
    Image.new("RGB", (20, 12), "white").save(image, image_format)
    return {
        "request_id": "ocr-test-01",
        "operation": operation,
        "image_base64": base64.b64encode(image.getvalue()).decode("ascii"),
        "managed_model": {
            "adapter_type": "openai_compatible", "base_url": "https://model.example/v1",
            "api_key": "synthetic-ocr-api-key", "model_name": "fixture-vision", "model_version": "test-v1",
        },
    }


def provider_response(result):
    return {"choices": [{"finish_reason": "stop", "message": {"role": "assistant", "content": json.dumps(result)}}]}


@pytest.mark.parametrize(("operation", "result"), [
    ("text", {"blocks": [{"text": "答案", "bbox": [10, 15, 70, 40], "confidence": 0.92}]}),
    ("formula", {"latex": "x^2=4", "confidence": 0.91}),
    ("formula_layout", {"regions": [{"bbox": [1, 2, 100, 70], "confidence": 0.9}]}),
])
def test_ocr_operations_send_original_image_to_managed_api(operation, result):
    request = payload(operation, "JPEG")
    api_key = request["managed_model"]["api_key"]
    expected_image = "data:image/jpeg;base64," + request["image_base64"]
    with patch("grading_agent.managed_model.public_json_transport", return_value=provider_response(result)) as send:
        assert recognize_ocr_vision(settings(), request) == {"result": result}
    send.assert_called_once()
    url, provider_payload, headers, _ = send.call_args.args
    assert url == "https://model.example/v1/chat/completions"
    assert headers["Authorization"] == "Bearer " + api_key
    assert api_key not in str(provider_payload)
    assert provider_payload["model"] == "fixture-vision"
    assert provider_payload["messages"][1]["content"][0]["image_url"]["url"] == expected_image


def test_native_ocr_uses_dashscope_multimodal_generation():
    request = payload("formula", "JPEG")
    request["managed_model"].update(adapter_type="dashscope_native", base_url="https://dashscope.aliyuncs.com/api/v1")
    result = {"latex": "", "confidence": 0.2}
    with patch("grading_agent.managed_model.public_json_transport", return_value={"output": provider_response(result)}) as send:
        assert recognize_ocr_vision(settings(), request) == {"result": result}
    url, provider_payload, _, _ = send.call_args.args
    assert url.endswith("/services/aigc/multimodal-generation/generation")
    assert provider_payload["input"]["messages"][1]["content"][0]["image"].startswith("data:image/jpeg;base64,")


@pytest.mark.parametrize("bbox", [[4, 2, 3, 5], [1, 2, 1, 5], [0, 3, 50, 2], [-1, 2, 8, 5]])
def test_model_returning_invalid_ocr_coordinates_is_rejected(bbox):
    result = {"blocks": [{"text": "答案", "bbox": bbox, "confidence": 0.9}]}
    with (
        patch("grading_agent.managed_model.public_json_transport", return_value=provider_response(result)),
        pytest.raises(AgentError) as raised,
    ):
        recognize_ocr_vision(settings(), payload("text"))
    assert raised.value.code == "model_output_invalid"


def test_missing_task_api_does_not_use_configured_global_model():
    request = payload("text")
    del request["managed_model"]
    with patch("grading_agent.managed_model.public_json_transport") as send, pytest.raises(AgentError) as raised:
        recognize_ocr_vision(settings(), request)
    assert raised.value.code == "ocr_vision_model_required"
    send.assert_not_called()

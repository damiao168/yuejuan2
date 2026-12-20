import base64
import hashlib
import io
import json
from unittest.mock import Mock

import pytest
from edugrade_worker_runtime import TaskLeaseContext
from ocr_worker.api import APIError, EduGradeClient
from ocr_worker.engine import InvalidOCRImage
from ocr_worker.formula_validation import FormulaAction, FormulaValidationResult
from ocr_worker.math_runner import MathUnderstandingRunner
from ocr_worker.paper_formula import PaperFormulaRunner
from ocr_worker.recognition_router import RecognitionRouter
from ocr_worker.runner import OCRRunner, WorkerConfig
from ocr_worker.vision_api import VisionRecognition
from PIL import Image

LEASE = TaskLeaseContext("runtime-1", "lease-1", "ocr-worker", "worker-1")


def _image() -> bytes:
    output = io.BytesIO()
    Image.new("RGB", (100, 80), "white").save(output, format="PNG")
    return output.getvalue()


def _response(result, *, revision="revision-1"):
    return {"model_version": "school-model-v2", "model_revision": revision, "result": result}


def test_gateway_recognition_sends_only_the_claimed_capability_and_image(monkeypatch):
    image = _image()
    client = EduGradeClient("https://api:8080", "operator", "worker", "test-only", "signed-token")
    request_mock = Mock()

    def send(req, *, timeout):
        request_mock(req, timeout)
        response = io.BytesIO(json.dumps(_response({"latex": "x=2", "confidence": 0.9})).encode())
        response.headers = {"Content-Type": "application/json"}
        return response

    monkeypatch.setattr("ocr_worker.api._open_request", send)
    assert client.recognize_vision(LEASE, "formula", image, "revision-1")["model_version"] == "school-model-v2"
    req, timeout = request_mock.call_args.args
    headers = {key.lower(): value for key, value in req.header_items()}
    assert req.full_url == "https://api:8080/api/v1/internal/worker/tasks/runtime-1/ocr-vision"
    assert timeout == 120
    assert headers["authorization"] == "Bearer signed-token"
    assert headers | {key.lower(): value for key, value in LEASE.capability_headers().items()} == headers
    assert json.loads(req.data) == {
        "operation": "formula", "image_base64": base64.b64encode(image).decode(),
        "expected_model_revision": "revision-1",
    }


def test_geometry_and_revision_are_relative_to_the_same_image_and_task():
    gateway = Mock()
    image = _image()
    gateway.recognize_vision.side_effect = [
        _response({"blocks": [{"text": "answer", "bbox": [100, 200, 300, 500], "confidence": 0.95}]}),
        _response({"regions": [{"bbox": [100, 200, 300, 500], "confidence": 0.91}]}),
        _response({"latex": "x=2", "confidence": 0.9}, revision="revision-2"),
    ]
    vision = VisionRecognition(gateway, LEASE)
    assert vision.recognize(image)[0].bbox == [10.0, 16.0, 20.0, 24.0]
    assert vision.detect(image, 0.8) == [([10.0, 16.0, 20.0, 24.0], 0.91)]
    with pytest.raises(APIError, match="model changed"):
        vision.recognize_formula(image)
    assert [call.args for call in gateway.recognize_vision.call_args_list] == [
        (LEASE, "text", image, ""),
        (LEASE, "formula_layout", image, "revision-1"),
        (LEASE, "formula", image, "revision-1"),
    ]


def test_invalid_image_is_not_sent_and_invalid_model_geometry_is_rejected():
    gateway = Mock()
    vision = VisionRecognition(gateway, LEASE)
    with pytest.raises(InvalidOCRImage):
        vision.recognize(b"invalid")
    gateway.recognize_vision.assert_not_called()
    gateway.recognize_vision.return_value = _response({
        "blocks": [{"text": "answer", "bbox": [0, 0, 1001, 100], "confidence": 0.95}],
    })
    with pytest.raises(APIError, match="bounding box"):
        vision.recognize(_image())


def test_old_scan_tiff_is_sent_as_png_at_the_original_size():
    encoded = io.BytesIO()
    Image.new("RGB", (100, 80), "white").save(encoded, format="TIFF")
    gateway = Mock()
    gateway.recognize_vision.return_value = _response({
        "blocks": [{"text": "answer", "bbox": [0, 0, 1000, 1000], "confidence": 0.9}],
    })
    vision = VisionRecognition(gateway, LEASE)
    assert vision.recognize(encoded.getvalue())[0].bbox == [0, 0, 100, 80]
    with Image.open(io.BytesIO(gateway.recognize_vision.call_args.args[2])) as uploaded:
        assert uploaded.format == "PNG"
        assert uploaded.size == (100, 80)


def test_submitted_ocr_uses_api_for_legacy_queue_and_restores_crop_offset():
    gateway = Mock()
    gateway.claim_tasks.return_value = [{
        "id": LEASE.task_id, "tenant_id": "school", "source_id": "ocr-1", "lease_token": LEASE.lease_token,
        "payload": {"engine": "paddleocr", "engine_version": "pp-ocrv5"},
    }]
    gateway.get_task_input.return_value = {"pages": [
        {"id": "page-1", "download_url": "/crop", "regions": [{"bbox": [10, 20, 30, 40]}]},
    ]}
    gateway.download.return_value = _image()
    gateway.recognize_vision.return_value = _response({
        "blocks": [{"text": "answer", "bbox": [0, 250, 500, 500], "confidence": 0.9}],
    })
    runner = OCRRunner(
        api=gateway, config=WorkerConfig(LEASE.worker_id), engine_for_task=lambda lease: VisionRecognition(gateway, lease),
    )
    assert runner.process_once() == 1
    assert gateway.recognize_vision.call_args.args[:2] == (LEASE, "text")
    _, completed_lease, output = gateway.complete_task.call_args.args
    assert completed_lease == LEASE
    assert output["model_version"] == "school-model-v2"
    assert output["results"][0]["bbox"] == [10.0, 30.0, 15.0, 10.0]
    gateway.fail_task.assert_not_called()


def test_multimodal_math_artifact_remains_a_review_candidate():
    gateway = Mock()
    verifier = Mock()
    image = _image()
    gateway.download.return_value = image
    gateway.get_math_task_input.return_value = {
        "task": {
            "answer_segment_id": "segment", "exam_question_snapshot_id": "snapshot", "subject_code": "mathematics",
            "input_hash": hashlib.sha256(image).hexdigest(), "region_kind": "text",
        },
        "image_url": "/crop",
    }
    gateway.recognize_vision.return_value = _response({
        "blocks": [{"text": "x=2", "bbox": [0, 0, 1000, 1000], "confidence": 1}],
    })

    def make_router(lease):
        vision = VisionRecognition(gateway, lease)
        return RecognitionRouter(text_engine=vision, formula_engine=vision, formula_detector=vision)

    runner = MathUnderstandingRunner(
        api=gateway, config=WorkerConfig(LEASE.worker_id), router_for_task=make_router, verifier=verifier,
    )
    runner._process({"id": LEASE.task_id, "lease_token": LEASE.lease_token, "source_type": "answer_segment"})
    artifact = gateway.complete_math_task.call_args.args[1]
    assert artifact["solution_graph"]["requires_human_review"] is True
    assert artifact["blocks"][0]["recognition_engine"] == "multimodal-api"
    assert artifact["blocks"][0]["recognition_version"] == "school-model-v2"


def test_paper_formula_keeps_legacy_policy_payload_on_the_task_vision_model():
    gateway = Mock()
    gateway.claim_paper_formula_tasks.return_value = [{
        "id": LEASE.task_id, "tenant_id": "school", "source_id": "paper-1", "lease_token": LEASE.lease_token,
        "payload": {
            "subject_code": "mathematics",
            "recognition_policy": {"formula_enabled": True, "layout_model": "PP-DocLayout_plus-L",
                                   "primary_formula_model": "PP-FormulaNet_plus-M",
                                   "fallback_formula_model": "PP-FormulaNet_plus-L"},
            "pages": [{"source_id": "source-1", "document_index": 0, "page_no": 1, "download_url": "/page"}],
        },
    }]
    gateway.download.return_value = _image()
    gateway.recognize_vision.side_effect = [
        _response({"regions": [{"bbox": [200, 200, 700, 700], "confidence": 0.9}]}),
        _response({"latex": "x=2", "confidence": 0.9}),
    ]
    validator = Mock(render_similarity_threshold=0.34)
    validator.validate.return_value = FormulaValidationResult(True, True, True, True, 0.9, FormulaAction.ACCEPT, ())
    runner = PaperFormulaRunner(
        api=gateway, config=WorkerConfig(LEASE.worker_id),
        vision_for_task=lambda lease: VisionRecognition(gateway, lease), validator=validator,
    )

    assert runner.process_once() == 1
    calls = [call.args for call in gateway.recognize_vision.call_args_list]
    assert [(lease, operation, revision) for lease, operation, _, revision in calls] == [
        (LEASE, "formula_layout", ""), (LEASE, "formula", "revision-1"),
    ]
    import_id, lease, result = gateway.complete_paper_import_formula.call_args.args
    assert (import_id, lease) == ("paper-1", LEASE)
    region, = result["regions"]
    assert region["detector_engine"] == "multimodal-api"
    assert region["detector_model"] == region["selected_model"] == "school-model-v2"
    assert region["selected_latex"] == "x=2"
    gateway.fail_paper_import.assert_not_called()

import io
from types import SimpleNamespace
from unittest.mock import Mock

import pytest
from ocr_worker import recognition_router as module
from ocr_worker.engine import OCRBlock
from ocr_worker.math_layout import FormulaRegion
from ocr_worker.math_runner import _build_artifact
from ocr_worker.recognition_router import (
    FormulaRecognitionResult,
    RecognitionRouter,
    RegionKind,
)
from PIL import Image


def formula(latex: str = "x=2", *, confidence: float = 0.9, status: str = "recognized", warnings: tuple[str, ...] = ()) -> FormulaRecognitionResult:
    return FormulaRecognitionResult(latex, latex, confidence, "fixture", "fixture-v1", status, warnings)


def region(index: int = 0, *, score: float = 0.9, complete: bool = True) -> FormulaRegion:
    bbox = (40.0 + index * 20, 10.0, 15.0, 20.0)
    return FormulaRegion(bbox, bbox, score, f"crop-{index}".encode(), complete, 0.0, 0)


def png() -> bytes:
    with Image.new("RGB", (100, 50), "white") as image:
        output = io.BytesIO()
        image.save(output, "PNG")
    return output.getvalue()


def text_engine(*, failed: bool = False) -> SimpleNamespace:
    return SimpleNamespace(recognize=Mock(side_effect=RuntimeError("text failed") if failed else None, return_value=[OCRBlock("说明", [0, 0, 20, 10], 0.9)]))


def mixed_router(monkeypatch: pytest.MonkeyPatch, engine: object, regions: list[FormulaRegion], *, text_failed: bool = False) -> RecognitionRouter:
    # 固定上游布局结果，不模拟真实 Paddle 检测；公开入口仍执行资格、候选、警告和文本合并。
    monkeypatch.setattr(module, "extract_formula_regions", lambda *_args, **_kwargs: ((100, 50), regions))
    return RecognitionRouter(text_engine=text_engine(failed=text_failed), formula_engine=engine, formula_detector=SimpleNamespace(model_version="layout-v1"), formula_batch_size=3)


@pytest.mark.parametrize("kind", list(RegionKind))
def test_empty_region_returns_before_text_or_formula_calls(kind: RegionKind) -> None:
    text = text_engine()
    engine = SimpleNamespace(recognize_formula=Mock(), recognize_formulas=Mock())
    result = RecognitionRouter(text_engine=text, formula_engine=engine).recognize("mathematics", kind, b"")
    assert result.kind is kind
    assert result.reason_code == "empty_region"
    assert result.requires_human_review
    text.recognize.assert_not_called()
    engine.recognize_formula.assert_not_called()
    engine.recognize_formulas.assert_not_called()


@pytest.mark.parametrize("confidence", [float("nan"), float("inf"), float("-inf")])
def test_mixed_text_fragments_with_nonfinite_confidence_require_review(monkeypatch: pytest.MonkeyPatch, confidence: float) -> None:
    engine = SimpleNamespace(recognize_formulas=Mock(return_value=[formula()]))
    router = mixed_router(monkeypatch, engine, [region()])
    router.text_engine = SimpleNamespace(recognize=Mock(return_value=[OCRBlock("abcdefghij", [0, 10, 100, 20], confidence)]))
    result = router.recognize("mathematics", RegionKind.MIXED, png())
    assert result.text_blocks
    assert all(block.confidence == 0 for block in result.text_blocks)
    artifact = _build_artifact({"answer_segment_id": "segment", "exam_question_snapshot_id": "snapshot", "subject_code": "mathematics", "input_hash": "hash"}, result, SimpleNamespace(normalize=lambda _latex: {"ast": {"kind": "equation"}}))
    assert artifact["solution_graph"]["requires_human_review"]


@pytest.mark.parametrize("error_type", [RuntimeError, ValueError])
def test_direct_formula_runtime_failure_keeps_original_review_reason(error_type: type[Exception]) -> None:
    text = text_engine()
    engine = SimpleNamespace(recognize_formula=Mock(side_effect=error_type("model failed")))
    result = RecognitionRouter(text_engine=text, formula_engine=engine).recognize("mathematics", RegionKind.FORMULA, png())
    assert result.reason_code == "formula_engine_failed"
    assert result.requires_human_review
    assert result.formula is None
    text.recognize.assert_not_called()


def test_none_direct_formula_result_keeps_original_attribute_error() -> None:
    engine = SimpleNamespace(recognize_formula=Mock(return_value=None))
    router = RecognitionRouter(text_engine=text_engine(), formula_engine=engine)
    image_bytes = png()
    with pytest.raises(AttributeError):
        router.recognize('mathematics', RegionKind.FORMULA, image_bytes)


def test_non_enum_kind_keeps_unknown_region_route() -> None:
    engine = SimpleNamespace(recognize_formula=Mock())
    result = RecognitionRouter(text_engine=text_engine(), formula_engine=engine).recognize("mathematics", "formula", png())
    assert result.kind is RegionKind.UNKNOWN
    assert result.reason_code == "unknown_region"
    engine.recognize_formula.assert_not_called()


def test_zero_confidence_remains_different_between_direct_and_mixed(monkeypatch: pytest.MonkeyPatch) -> None:
    prediction = formula(confidence=0)
    engine = SimpleNamespace(recognize_formula=Mock(return_value=prediction), recognize_formulas=Mock(return_value=[prediction]))
    router = mixed_router(monkeypatch, engine, [region()])
    direct = router.recognize("mathematics", RegionKind.FORMULA, png())
    mixed = router.recognize("mathematics", RegionKind.MIXED, png())
    assert direct.requires_human_review
    assert direct.reason_code == "ambiguous_formula"
    assert not mixed.requires_human_review
    assert mixed.reason_code == ""
    assert mixed.formula_regions[0].formula is prediction


def test_mixed_ineligible_regions_keep_order_and_warnings_without_inference(monkeypatch: pytest.MonkeyPatch) -> None:
    engine = SimpleNamespace(recognize_formulas=Mock())
    regions = [region(0, score=0.2, complete=False), region(1, complete=False)]
    result = mixed_router(monkeypatch, engine, regions).recognize("mathematics", RegionKind.MIXED, png())
    engine.recognize_formulas.assert_not_called()
    assert [item.bbox for item in result.formula_regions] == [item.bbox for item in regions]
    assert result.formula_regions[0].warnings == ("low_detector_confidence", "incomplete_formula_crop")
    assert result.formula_regions[1].warnings == ("incomplete_formula_crop",)
    assert all(item.candidates == () and item.selected_candidate is None for item in result.formula_regions)
    assert result.reason_code == "ambiguous_formula"
    assert result.preserve_image_evidence
    assert result.requires_human_review


@pytest.mark.parametrize("predictions", [[], None])
def test_mixed_incomplete_or_invalid_batch_keeps_failure_priority(monkeypatch: pytest.MonkeyPatch, predictions: object) -> None:
    engine = SimpleNamespace(recognize_formulas=Mock(return_value=predictions))
    result = mixed_router(monkeypatch, engine, [region()]).recognize("mathematics", RegionKind.MIXED, png())
    engine.recognize_formulas.assert_called_once_with([b"crop-0"], batch_size=3)
    assert result.reason_code == "formula_engine_failed"
    assert result.formula_regions[0].warnings == ("formula_engine_failed",)
    assert result.formula_regions[0].candidates == ()
    assert result.text_blocks[0].text == "说明"


def test_mixed_fallback_aligns_eligible_crops_and_survives_text_failure(monkeypatch: pytest.MonkeyPatch) -> None:
    predictions = [formula("x=1", warnings=("model-warning", "model-warning")), formula("y=2")]
    engine = SimpleNamespace(recognize_formula=Mock(side_effect=predictions))
    regions = [region(0), region(1, score=0.2), region(2)]
    result = mixed_router(monkeypatch, engine, regions, text_failed=True).recognize("mathematics", RegionKind.MIXED, png())
    assert [call.args[0] for call in engine.recognize_formula.call_args_list] == [b"crop-0", b"crop-2"]
    assert result.text_blocks == ()
    assert [item.formula for item in result.formula_regions] == [predictions[0], None, predictions[1]]
    assert result.formula_regions[0].warnings == ("model-warning",)
    assert result.reason_code == "ambiguous_formula"


def test_mixed_none_batch_item_remains_ambiguous_without_runtime_failure(monkeypatch: pytest.MonkeyPatch) -> None:
    engine = SimpleNamespace(recognize_formulas=Mock(return_value=[None]))
    result = mixed_router(monkeypatch, engine, [region()]).recognize("mathematics", RegionKind.MIXED, png())
    assert result.reason_code == "ambiguous_formula"
    assert result.formula_regions[0].warnings == ()
    assert result.formula_regions[0].candidates == ()
    assert result.requires_human_review


def test_mixed_missing_engine_warning_order_precedes_ambiguity(monkeypatch: pytest.MonkeyPatch) -> None:
    result = mixed_router(monkeypatch, None, [region(score=0.2, complete=False)]).recognize("mathematics", RegionKind.MIXED, png())
    assert result.reason_code == "formula_engine_unavailable"
    assert result.formula_regions[0].warnings == ("low_detector_confidence", "incomplete_formula_crop", "formula_engine_unavailable")

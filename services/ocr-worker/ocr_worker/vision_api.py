from __future__ import annotations

import io
from typing import Any

from edugrade_worker_runtime import TaskLeaseContext
from edugrade_worker_runtime.images import open_image_header

from .api import APIError, EduGradeClient
from .engine import VISION_ENGINE, VISION_PROTOCOL_VERSION, InvalidOCRImage, OCRBlock
from .math_layout import merge_formula_boxes
from .recognition_router import FormulaRecognitionResult, canonicalize_latex

_MAX_IMAGE_BYTES = 12 * 1024 * 1024
_MAX_RESULT_ITEMS = 2_000


class VisionRecognition:
    """使用同一任务租约调用租户的多模态模型，返回可定位到输入图的识别候选。"""

    engine_name = VISION_ENGINE
    device = "api"
    initialized = True

    def __init__(self, api: EduGradeClient, lease: TaskLeaseContext) -> None:
        self.api = api
        self.lease = lease
        self.model_version = VISION_PROTOCOL_VERSION
        self.model_revision = ""

    def initialize(self) -> None:
        pass

    def recognize(self, image_bytes: bytes) -> list[OCRBlock]:
        result, size = self._request("text", image_bytes)
        blocks = []
        for block in _items(result, "blocks"):
            value = block.get("text")
            if not isinstance(value, str) or not value.strip() or len(value) > 10_000:
                raise APIError("invalid vision OCR text block")
            blocks.append(OCRBlock(value, _box(block, size), _confidence(block)))
        return blocks

    def detect(self, image: bytes, min_score: float) -> list[tuple[list[float], float]]:
        result, size = self._request("formula_layout", image)
        regions = [(_box(item, size), _confidence(item)) for item in _items(result, "regions")]
        return merge_formula_boxes([(box, score) for box, score in regions if score >= min_score])

    def recognize_formula(self, image_bytes: bytes) -> FormulaRecognitionResult:
        result, _ = self._request("formula", image_bytes)
        latex = result.get("latex")
        if not isinstance(latex, str) or len(latex) > 10_000:
            raise APIError("invalid vision formula candidate")
        canonical = canonicalize_latex(latex)
        return FormulaRecognitionResult(
            latex, canonical, _confidence(result), self.engine_name, self.model_version,
            "recognized" if canonical else "failed",
        )

    def recognize_formulas(self, images: list[bytes], batch_size: int = 4) -> list[FormulaRecognitionResult]:
        # 每次调用只带一张裁图，结果顺序严格对应调用方给出的区域。
        return [self.recognize_formula(image) for image in images]

    def _request(self, operation: str, image: bytes) -> tuple[dict[str, Any], tuple[int, int]]:
        try:
            if not image or len(image) > _MAX_IMAGE_BYTES:
                raise ValueError("image size out of range")
            with open_image_header(image) as source:
                size = source.size
                if source.format == "TIFF":
                    # 旧扫描输入可以是 TIFF。转 PNG 保留原始像素坐标，供模型 API 读取。
                    with io.BytesIO() as stream, source.convert("RGB") as rgb:
                        rgb.save(stream, format="PNG")
                        if stream.tell() > _MAX_IMAGE_BYTES:
                            raise ValueError("converted image size out of range")
                        image = stream.getvalue()
        except (OSError, SyntaxError, ValueError) as exc:
            raise InvalidOCRImage("invalid vision input image") from exc
        response = self.api.recognize_vision(self.lease, operation, image, self.model_revision)
        if not isinstance(response, dict):
            raise APIError("invalid vision OCR response")
        version = response.get("model_version")
        revision = response.get("model_revision")
        result = response.get("result")
        if (
            not isinstance(version, str) or not version.strip() or len(version) > 256
            or not isinstance(revision, str) or not revision.strip() or len(revision) > 256
            or not isinstance(result, dict)
        ):
            raise APIError("invalid vision OCR response")
        # 单个任务可能识别多张裁图。学校切换模型后不能混写两版识别证据，重试会重新读取配置。
        if self.model_revision and (revision != self.model_revision or version != self.model_version):
            raise APIError("vision OCR model changed")
        self.model_revision = revision
        self.model_version = version
        return result, size


def _items(result: dict[str, Any], field: str) -> list[dict[str, Any]]:
    items = result.get(field)
    if not isinstance(items, list) or len(items) > _MAX_RESULT_ITEMS or any(not isinstance(item, dict) for item in items):
        raise APIError("invalid vision OCR regions")
    return items


def _confidence(item: dict[str, Any]) -> float:
    score = item.get("confidence")
    if type(score) not in (float, int) or not 0 <= score <= 1:
        raise APIError("invalid vision OCR confidence")
    return float(score)


def _box(item: dict[str, Any], size: tuple[int, int]) -> list[float]:
    coords = item.get("bbox")
    if (
        not isinstance(coords, list) or len(coords) != 4
        or any(type(value) not in (float, int) or not 0 <= value <= 1000 for value in coords)
    ):
        raise APIError("invalid vision OCR bounding box")
    left, top, right, bottom = coords
    if not (left < right and top < bottom):
        raise APIError("invalid vision OCR bounding box")
    # 模型返回相对于本次上传图的千分位角点。下游接收输入图内的像素 x/y/宽/高。
    width, height = size
    return [left * width / 1000, top * height / 1000, (right - left) * width / 1000, (bottom - top) * height / 1000]

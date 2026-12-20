from __future__ import annotations

import io
import math
from dataclasses import dataclass
from typing import Any, Protocol

from edugrade_worker_runtime.images import open_safe_image

FORMULA_DETECTOR_ACCEPT_SCORE = 0.65
FORMULA_EDGE_INK_THRESHOLD = 0.08


class FormulaLayoutDetector(Protocol):
    model_version: str

    @property
    def initialized(self) -> bool: ...

    def initialize(self) -> None: ...

    def detect(self, image: bytes, min_score: float) -> list[tuple[list[float], float]]: ...


@dataclass(frozen=True)
class FormulaRegion:
    """One formula ROI in source-image pixel coordinates."""

    bbox: tuple[float, float, float, float]
    crop_bbox: tuple[float, float, float, float]
    detector_confidence: float
    crop: bytes
    crop_complete: bool
    edge_ink_ratio: float
    recrop_count: int


def open_image(data: bytes) -> Any:
    # 检测器和裁片使用同一份原图像素坐标，解码时只限制像素数，不缩放。
    with open_safe_image(data) as source:
        return source.convert("RGB")


def extract_formula_regions(
    image_bytes: bytes,
    detector: FormulaLayoutDetector,
    *,
    min_score: float = 0.45,
    padding: int = 12,
    max_padding: int = 96,
    max_padding_height_ratio: float = 0.75,
    edge_threshold: float = FORMULA_EDGE_INK_THRESHOLD,
) -> tuple[tuple[int, int], list[FormulaRegion]]:
    image = open_image(image_bytes)
    try:
        regions = []
        for bbox, score in detector.detect(image_bytes, min_score):
            crop, padded_bbox, edge_ink, recrop_count, crop_complete = adaptive_crop_formula(
                image,
                bbox,
                padding,
                max_padding=max_padding,
                max_padding_height_ratio=max_padding_height_ratio,
                edge_threshold=edge_threshold,
            )
            regions.append(
                FormulaRegion(
                    bbox=tuple(float(value) for value in bbox),
                    crop_bbox=tuple(padded_bbox),
                    detector_confidence=max(0.0, min(1.0, float(score))),
                    crop=crop,
                    crop_complete=crop_complete,
                    edge_ink_ratio=edge_ink,
                    recrop_count=recrop_count,
                )
            )
        return (image.width, image.height), regions
    finally:
        image.close()


def adaptive_crop_formula(
    image: Any,
    bbox: list[float],
    padding: int,
    *,
    max_padding: int = 96,
    max_padding_height_ratio: float = 0.75,
    edge_threshold: float = FORMULA_EDGE_INK_THRESHOLD,
) -> tuple[bytes, list[float], float, int, bool]:
    current_padding = max(0, padding)
    # 对大型独立公式适用的绝对扩展量，可能会
    # 把周围文字纳入小型行内公式。扩展范围应同时
    # 受配置上限和检测框高度约束。
    detected_height = max(1.0, abs(float(bbox[3])))
    proportional_limit = math.ceil(detected_height * max(0.25, max_padding_height_ratio))
    max_padding = max(current_padding, min(max_padding, proportional_limit))
    recrop_count = 0
    while True:
        crop, padded_bbox, edge_ink = crop_formula(image, bbox, current_padding)
        if edge_ink <= edge_threshold:
            return crop, padded_bbox, edge_ink, recrop_count, True
        left, top, width, height = padded_bbox
        has_room = left > 0 or top > 0 or left + width < image.width or top + height < image.height
        if not has_room or current_padding >= max_padding:
            return crop, padded_bbox, edge_ink, recrop_count, False
        next_padding = min(max_padding, max(current_padding + 8, current_padding * 2, 16))
        if next_padding == current_padding:
            return crop, padded_bbox, edge_ink, recrop_count, False
        current_padding = next_padding
        recrop_count += 1


def crop_formula(image: Any, bbox: list[float], padding: int) -> tuple[bytes, list[float], float]:
    x, y, width, height = bbox
    left, top = max(0, math.floor(x - padding)), max(0, math.floor(y - padding))
    right, bottom = min(image.width, math.ceil(x + width + padding)), min(image.height, math.ceil(y + height + padding))
    crop = image.crop((left, top, right, bottom))
    gray = crop.convert("L")
    pixels = gray.load()
    band = max(1, min(3, crop.width // 8, crop.height // 8))
    sides = [
        [pixels[xx, yy] < 200 for yy in range(crop.height) for xx in range(band)],
        [pixels[xx, yy] < 200 for yy in range(crop.height) for xx in range(max(0, crop.width - band), crop.width)],
        [pixels[xx, yy] < 200 for yy in range(band) for xx in range(crop.width)],
        [pixels[xx, yy] < 200 for yy in range(max(0, crop.height - band), crop.height) for xx in range(crop.width)],
    ]
    # 用四边中最大的墨迹比例发现截断迹象；这是扩裁启发式，不是完整性证明。
    edge_ink = max((sum(side) / len(side) for side in sides if side), default=1.0)
    output = io.BytesIO()
    crop.save(output, format="PNG")
    crop.close()
    gray.close()
    return output.getvalue(), [float(left), float(top), float(right - left), float(bottom - top)], edge_ink


def merge_formula_boxes(boxes: list[tuple[list[float], float]]) -> list[tuple[list[float], float]]:
    pending = sorted(boxes, key=lambda item: (item[0][1], item[0][0]))
    merged: list[tuple[list[float], float]] = []
    for box, score in pending:
        merged_into_existing = False
        for existing_index, (previous, previous_score) in enumerate(merged):
            intersection = intersection_area(previous, box)
            smaller_area = min(previous[2] * previous[3], box[2] * box[3])
            vertical_overlap = max(
                0,
                min(previous[1] + previous[3], box[1] + box[3]) - max(previous[1], box[1]),
            )
            gap = box[0] - (previous[0] + previous[2])
            duplicate = smaller_area > 0 and intersection / smaller_area >= 0.70
            adjacent_fragment = vertical_overlap >= min(previous[3], box[3]) * 0.6 and -4 <= gap <= 16
            if duplicate or adjacent_fragment:
                x1, y1 = min(previous[0], box[0]), min(previous[1], box[1])
                x2 = max(previous[0] + previous[2], box[0] + box[2])
                y2 = max(previous[1] + previous[3], box[1] + box[3])
                merged[existing_index] = ([x1, y1, x2 - x1, y2 - y1], max(score, previous_score))
                merged_into_existing = True
                break
        if not merged_into_existing:
            merged.append((box, score))
    return sorted(merged, key=lambda item: (item[0][1], item[0][0]))


def intersection_area(left: list[float] | tuple[float, ...], right: list[float] | tuple[float, ...]) -> float:
    width = min(left[0] + left[2], right[0] + right[2]) - max(left[0], right[0])
    height = min(left[1] + left[3], right[1] + right[3]) - max(left[1], right[1])
    return max(0.0, width) * max(0.0, height)


# 为现有 paper-formula 导入和测试保留兼容别名。新代码
# 应使用上面的公开名称。_crop_formula 与 _intersection_area 暂未发现仓库内调用，
# 但它们属于旧版本兼容入口；确认旧调用方迁移后再一起移除，不能只凭本模块未使用就删除。
_adaptive_crop_formula = adaptive_crop_formula
_crop_formula = crop_formula
_merge_formula_boxes = merge_formula_boxes
_intersection_area = intersection_area

from __future__ import annotations

from dataclasses import dataclass
from typing import Protocol

VISION_ENGINE = "multimodal-api"
VISION_PROTOCOL_VERSION = "vision-v1"


class InvalidOCRImage(ValueError):
    """原图格式或尺寸无效，使用同一输入重试不会恢复。"""


@dataclass(frozen=True)
class OCRBlock:
    text: str
    bbox: list[float]
    confidence: float


class OCREngine(Protocol):
    model_version: str
    device: str

    def initialize(self) -> None:
        ...

    def recognize(self, image_bytes: bytes) -> list[OCRBlock]:
        ...

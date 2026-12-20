from __future__ import annotations

import io
import warnings
from collections.abc import Iterator
from contextlib import closing, contextmanager
from pathlib import Path
from threading import Lock
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from PIL.Image import Image as PillowImage

DEFAULT_MAX_IMAGE_PIXELS = 50_000_000
_IMAGE_OPEN_LOCK = Lock()


class ImageHeaderError(ValueError):
    """图像头部无法提供可用的解码参数。"""


class ImageDimensionsError(ImageHeaderError):
    """图像尺寸超出允许范围。"""


@contextmanager
def open_safe_image(raw: bytes, *, max_pixels: int = DEFAULT_MAX_IMAGE_PIXELS) -> Iterator[PillowImage]:
    """加载原尺寸的单页图像，退出 with 时关闭输入流。"""
    with open_image_header(raw, max_pixels=max_pixels) as source:
        source.load()
        yield source


def validate_image_header(raw: bytes, *, max_pixels: int = DEFAULT_MAX_IMAGE_PIXELS) -> None:
    """核对图像格式和像素上限，供随后自行解码原图的引擎使用。"""
    with open_image_header(raw, max_pixels=max_pixels):
        pass


@contextmanager
def open_image_header(
    raw: bytes | Path, *, max_pixels: int = DEFAULT_MAX_IMAGE_PIXELS, strict_metadata: bool = False,
) -> Iterator[PillowImage]:
    """在像素上限内打开图像供调用方查验元数据，退出 with 时关闭输入流。"""
    from PIL import Image

    with raw.open("rb") if isinstance(raw, Path) else io.BytesIO(raw) as stream:
        # WebP 插件打开时即分配画布。只读固定长度头部，磁盘上的扫描文件仍按需读取。
        prefix = stream.read(30)
        if prefix[:4] == b"RIFF" and prefix[8:12] == b"WEBP":
            _validate_dimensions(_webp_dimensions(prefix), max_pixels)
        stream.seek(0)
        try:
            # Python 3.11 的警告过滤器由线程共享，限制警告规则仅覆盖打开阶段。
            with _IMAGE_OPEN_LOCK, warnings.catch_warnings():
                warnings.simplefilter("error", UserWarning if strict_metadata else Image.DecompressionBombWarning)
                source = Image.open(stream, formats=("JPEG", "PNG", "TIFF", "WEBP"))
        except (Image.DecompressionBombError, Image.DecompressionBombWarning) as exc:
            raise ImageDimensionsError("image_dimensions_out_of_range") from exc
        with closing(source):
            _validate_dimensions(source.size, max_pixels)
            yield source


def _validate_dimensions(size: tuple[int, int], max_pixels: int) -> None:
    width, height = size
    if width <= 0 or height <= 0 or width * height > max_pixels:
        raise ImageDimensionsError("image_dimensions_out_of_range")


def _webp_dimensions(raw: bytes) -> tuple[int, int]:
    # 第一个 RIFF 块给出画布尺寸。简单有损和无损文件使用各自的帧头编码。
    chunk = raw[12:16]
    if chunk == b"VP8X" and len(raw) >= 30:
        return int.from_bytes(raw[24:27], "little") + 1, int.from_bytes(raw[27:30], "little") + 1
    if chunk == b"VP8 " and len(raw) >= 30 and raw[23:26] == b"\x9d\x01\x2a":
        return int.from_bytes(raw[26:28], "little") & 0x3FFF, int.from_bytes(raw[28:30], "little") & 0x3FFF
    if chunk == b"VP8L" and len(raw) >= 25 and raw[20] == 0x2F:
        bits = int.from_bytes(raw[21:25], "little")
        return (bits & 0x3FFF) + 1, ((bits >> 14) & 0x3FFF) + 1
    raise ImageHeaderError("invalid_webp_header")

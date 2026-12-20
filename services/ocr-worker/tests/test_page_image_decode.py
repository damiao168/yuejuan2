from __future__ import annotations

from io import BytesIO
from unittest.mock import MagicMock

import pytest
from edugrade_worker_runtime.images import open_safe_image, validate_image_header
from ocr_worker.formula_validation import formula_image_similarity
from ocr_worker.math_layout import open_image
from ocr_worker.runner import _decode_region_page
from PIL import Image, UnidentifiedImageError


@pytest.mark.parametrize("decode", [_decode_region_page, open_image])
@pytest.mark.parametrize("image_format", ["PNG", "JPEG"])
def test_ocr_decode_preserves_original_pixel_dimensions(decode, image_format):
    buffer = BytesIO()
    with Image.new("L", (12, 17)) as source:
        source.save(buffer, format=image_format)
    with decode(buffer.getvalue()) as page:
        assert (page.size, page.mode) == ((12, 17), "RGB")


@pytest.mark.parametrize("decode", [_decode_region_page, open_image])
@pytest.mark.parametrize("size", [(0, 17), (12, 0), (10_001, 5_000)])
def test_ocr_decode_rejects_invalid_dimensions_before_loading(decode, size, monkeypatch):
    source = MagicMock()
    source.size = size
    monkeypatch.setattr(Image, "open", lambda *_args, **_kwargs: source)
    with pytest.raises(ValueError, match="image_dimensions_out_of_range|page decode failed"):
        decode(b"fixture")
    source.load.assert_not_called()
    source.close.assert_called_once()


def test_image_metadata_at_pixel_limit_is_allowed(monkeypatch):
    source = MagicMock()
    source.__enter__.return_value = source
    # 只模拟尺寸元数据，以免测试为边界值申请完整像素缓冲区。
    source.size = (10_000, 5_000)
    pillow_limit = Image.MAX_IMAGE_PIXELS
    monkeypatch.setattr(Image, "open", lambda *_args, **_kwargs: source)
    with open_safe_image(b"fixture") as image:
        assert image is source
        source.load.assert_called_once()
    assert Image.MAX_IMAGE_PIXELS == pillow_limit


@pytest.mark.parametrize("oversized_input", [0, 1])
def test_formula_comparison_checks_each_image_before_loading(oversized_input, monkeypatch):
    buffer = BytesIO()
    with Image.new("L", (12, 17), "white") as crop:
        crop.save(buffer, format="PNG")
    images = [buffer.getvalue(), buffer.getvalue()]
    images[oversized_input] = b"fixture"
    oversized = MagicMock()
    oversized.size = (10_001, 5_000)
    pillow_open = Image.open

    def open_image_or_oversized_metadata(stream, *args, **kwargs):
        if stream.getvalue() == images[oversized_input]:
            return oversized
        return pillow_open(stream, *args, **kwargs)

    monkeypatch.setattr(Image, "open", open_image_or_oversized_metadata)
    with pytest.raises(ValueError, match="image_dimensions_out_of_range"):
        formula_image_similarity(*images)
    oversized.load.assert_not_called()


@pytest.mark.parametrize("failure", [Image.DecompressionBombError, Image.DecompressionBombWarning])
def test_image_metadata_error_maps_to_dimension_failure(failure, monkeypatch):
    def fail_to_open(*_args, **_kwargs):
        raise failure("fixture")

    monkeypatch.setattr(Image, "open", fail_to_open)
    with (
        pytest.raises(ValueError, match="image_dimensions_out_of_range") as exc_info,
        open_safe_image(b"fixture"),
    ):
        pytest.fail("图片元数据校验失败后不应返回图像")
    assert isinstance(exc_info.value.__cause__, failure)


def test_unsupported_format_is_rejected():
    buffer = BytesIO()
    with Image.new("RGB", (12, 17)) as source:
        source.save(buffer, format="GIF")
    with pytest.raises(UnidentifiedImageError):
        open_image(buffer.getvalue())


@pytest.mark.parametrize(("mode", "lossless", "chunk"), [
    ("RGB", False, b"VP8 "),
    ("RGB", True, b"VP8L"),
    ("RGBA", False, b"VP8X"),
])
def test_webp_checks_canvas_limit_before_pillow_opens_decoder(mode, lossless, chunk, monkeypatch):
    buffer = BytesIO()
    color = (12, 34, 56, 128) if mode == "RGBA" else (12, 34, 56)
    with Image.new(mode, (12, 17), color) as source:
        source.save(buffer, format="WEBP", lossless=lossless)
    original = buffer.getvalue()
    assert original[12:16] == chunk
    validate_image_header(original, max_pixels=204)
    open_decoder = MagicMock(side_effect=AssertionError("over-budget WebP reached the decoder"))
    monkeypatch.setattr(Image, "open", open_decoder)
    with pytest.raises(ValueError, match="image_dimensions_out_of_range"):
        validate_image_header(original, max_pixels=203)
    open_decoder.assert_not_called()

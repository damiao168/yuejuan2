import io
from unittest.mock import Mock

import pytest
from page_processing import decoder
from PIL import Image


def source_frames(monkeypatch: pytest.MonkeyPatch, *, source_format: str = "TIFF", load_error: type[Exception] | None = None) -> tuple[Image.Image, list[int]]:
    buffer = io.BytesIO()
    with Image.new("RGB", (10, 10), "white") as first, Image.new("RGB", (10, 10), "gray") as second:
        first.save(buffer, format="TIFF", save_all=True, append_images=[second])
    source = Image.open(buffer)
    assert source.n_frames == 2
    source.format = source_format
    original_load = source.load
    loaded: list[int] = []

    def load_frame():
        loaded.append(source.tell())
        if source.tell() == 1 and load_error:
            raise load_error("frame load failed")
        return original_load()

    monkeypatch.setattr(source, "load", load_frame)
    monkeypatch.setattr(source, "close", Mock(wraps=source.close))
    monkeypatch.setattr(decoder.Image, "open", lambda _data, *, formats: source)
    return source, loaded


@pytest.mark.parametrize(
    ("limits", "expected"),
    [
        ({"max_pages": 1}, "image_frame_limit_exceeded"),
        ({"max_page_pixels": 50}, "page_pixel_limit_exceeded"),
        ({"max_total_pixels": 150}, "document_pixel_limit_exceeded"),
    ],
)
def test_preflight_limits_close_source_without_loading_any_frames(monkeypatch: pytest.MonkeyPatch, limits: dict, expected: str) -> None:
    source, loaded = source_frames(monkeypatch)
    with (
        pytest.raises(decoder.DecodeError, match=expected),
        decoder.open_decoded_document(b"image bytes", "image/tiff", **limits),
    ):
        pytest.fail("输入超限时仍可开始上传")
    source.close.assert_called_once()
    assert not loaded


@pytest.mark.parametrize(
    ("source_format", "content_type", "data", "load_error", "expected"),
    [
        ("PNG", "image/png", b"image bytes", OSError, "unsupported_or_invalid_image"),
        ("TIFF", "image/jpeg", b"image bytes", ValueError, "invalid_tiff"),
        ("PNG", "image/tiff", b"image bytes", Image.DecompressionBombError, "invalid_tiff"),
        ("PNG", "image/png", b"II*\x00image bytes", OSError, "invalid_tiff"),
    ],
)
def test_preflight_detects_late_corruption_before_encoding(monkeypatch: pytest.MonkeyPatch, source_format: str, content_type: str, data: bytes, load_error: type[Exception], expected: str) -> None:
    source, loaded = source_frames(monkeypatch, source_format=source_format, load_error=load_error)
    with pytest.raises(decoder.DecodeError, match=expected) as caught, decoder.open_decoded_document(data, content_type):
        pytest.fail("末帧损坏也必须在首帧上传前报告")
    assert isinstance(caught.value.__cause__, load_error)
    assert loaded[0] == 0 and loaded[-1] == 1
    source.close.assert_called_once()


def test_success_reuses_source_for_each_frame_and_closes_on_early_exit(monkeypatch: pytest.MonkeyPatch) -> None:
    source, _ = source_frames(monkeypatch)
    encode = Mock(wraps=decoder._encode_page)
    monkeypatch.setattr(decoder, "_encode_page", encode)
    with decoder.open_decoded_document(b"image bytes", "application/octet-stream") as document:
        assert document.content_type == "image/tiff" and document.page_count == 2
        encode.assert_not_called()
        page = next(document.pages)
        assert (page.index, page.width, page.height) == (1, 10, 10)
        assert page.png.startswith(b"\x89PNG")
        encode.assert_called_once_with(source, 1, 0, 50_000_000, 1_000_000_000)
        source.close.assert_not_called()
    assert list(document.pages) == []
    source.close.assert_called_once()

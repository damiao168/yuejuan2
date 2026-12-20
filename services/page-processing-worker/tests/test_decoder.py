from __future__ import annotations

import io
from concurrent.futures import ThreadPoolExecutor
from unittest.mock import Mock

import pypdfium2 as pdfium
import pytest
from page_processing.decoder import (
    PDFIUM_LOCK,
    DecodeError,
    decode_document,
    open_decoded_document,
)
from page_processing.registration_images import _decode_pdf_page
from PIL import Image


def test_decodes_single_image_to_rgb_png() -> None:
    source = io.BytesIO()
    Image.new("L", (320, 480), color=240).save(source, format="JPEG")
    pages, detected = decode_document(source.getvalue(), "image/jpeg")
    assert detected == "image/jpeg"
    assert len(pages) == 1
    assert (pages[0].width, pages[0].height) == (320, 480)
    assert pages[0].png.startswith(b"\x89PNG")


def test_decodes_multiframe_tiff() -> None:
    source = io.BytesIO()
    first = Image.new("RGB", (100, 200), "white")
    second = Image.new("RGB", (100, 200), "gray")
    first.save(source, format="TIFF", save_all=True, append_images=[second])
    pages, detected = decode_document(source.getvalue(), "image/tiff")
    assert detected == "image/tiff"
    assert len(pages) == 2


def test_checks_canvas_before_opening_a_webp_path(tmp_path, monkeypatch) -> None:
    scan = tmp_path / "page.webp"
    with Image.new("RGB", (32, 24), "white") as image:
        image.save(scan, format="WEBP")
    pillow_open = Mock(wraps=Image.open)
    monkeypatch.setattr(Image, "open", pillow_open)

    with pytest.raises(DecodeError, match="page_pixel_limit_exceeded"), open_decoded_document(
        scan, "image/webp", max_page_pixels=767,
    ):
        pytest.fail("画布超过上限的扫描件不能进入 Pillow")
    pillow_open.assert_not_called()

    with open_decoded_document(scan, "image/webp", max_page_pixels=768) as document:
        page, = document.pages
        assert (document.content_type, page.width, page.height) == ("image/webp", 32, 24)


@pytest.mark.parametrize(
    ("mode", "compression"),
    [("1", "group4"), ("L", "tiff_lzw"), ("RGB", "tiff_adobe_deflate")],
)
def test_decodes_production_tiff_modes(mode: str, compression: str) -> None:
    source = io.BytesIO()
    first = Image.new(mode, (96, 128), 1 if mode == "1" else 240)
    second = Image.new(mode, (96, 128), 0 if mode == "1" else 180)
    first.save(source, format="TIFF", compression=compression, save_all=True, append_images=[second])
    pages, detected = decode_document(source.getvalue(), "application/octet-stream")
    assert detected == "image/tiff"
    assert [(page.width, page.height) for page in pages] == [(96, 128), (96, 128)]
    assert all(page.png.startswith(b"\x89PNG") for page in pages)


def test_sniffs_real_format_before_declared_mime() -> None:
    source = io.BytesIO()
    Image.new("RGB", (40, 50), "white").save(source, format="TIFF")
    pages, detected = decode_document(source.getvalue(), "application/pdf")
    assert len(pages) == 1
    assert detected == "image/tiff"


def test_rejects_tiff_frame_and_total_pixel_limits_before_materializing_all_pages() -> None:
    source = io.BytesIO()
    frames = [Image.new("L", (100, 100), color=index * 20) for index in range(3)]
    frames[0].save(source, format="TIFF", save_all=True, append_images=frames[1:])
    source_bytes = source.getvalue()
    with pytest.raises(DecodeError, match='image_frame_limit_exceeded'):
        decode_document(source_bytes, 'image/tiff', max_pages=2)
    source_bytes = source.getvalue()
    with pytest.raises(DecodeError, match='document_pixel_limit_exceeded'):
        decode_document(source_bytes, 'image/tiff', max_total_pixels=20000)


def test_reports_stable_error_for_truncated_tiff() -> None:
    source = io.BytesIO()
    Image.new("RGB", (100, 100), "white").save(source, format="TIFF")
    source_bytes = source.getvalue()
    with pytest.raises(DecodeError, match='invalid_tiff'):
        decode_document(source_bytes[:64], 'image/tiff')


def test_decodes_pdf_pages() -> None:
    document = pdfium.PdfDocument.new()
    document.new_page(144, 216)
    document.new_page(144, 216)
    source = io.BytesIO()
    document.save(source)
    document.close()
    pages, detected = decode_document(source.getvalue(), "application/pdf", render_dpi=72)
    assert detected == "application/pdf"
    assert len(pages) == 2
    assert (pages[0].width, pages[0].height) == (144, 216)


def test_streaming_pdf_releases_shared_native_lock_between_pages(monkeypatch: pytest.MonkeyPatch) -> None:
    with io.BytesIO() as source:
        document = pdfium.PdfDocument.new()
        try:
            document.new_page(20, 30).close()
            document.new_page(40, 50).close()
            document.save(source)
            data = source.getvalue()
        finally:
            document.close()

    open_pdf = pdfium.PdfDocument

    def open_with_native_lock(data):
        assert PDFIUM_LOCK.locked()
        return open_pdf(data)

    monkeypatch.setattr(pdfium, "PdfDocument", open_with_native_lock)
    with (
        ThreadPoolExecutor(max_workers=1) as pool,
        open_decoded_document(data, "application/pdf", render_dpi=72) as decoded,
    ):
        assert next(decoded.pages).width == 20
        # 模板渲染在另一线程进入同一 PDFium 锁，流式解码停在待上传的页面。
        template = pool.submit(_decode_pdf_page, data, 72, 2).result(timeout=5)
        assert template.shape == (50, 40, 3)
        assert next(decoded.pages).width == 40


def test_rejects_limits_and_invalid_input() -> None:
    with pytest.raises(DecodeError):
        decode_document(b"not-an-image", "image/png")
    source = io.BytesIO()
    Image.new("RGB", (200, 200), "white").save(source, format="PNG")
    source_bytes = source.getvalue()
    with pytest.raises(DecodeError, match='page_pixel_limit_exceeded'):
        decode_document(source_bytes, 'image/png', max_page_pixels=100)


def test_rejects_unsafe_render_configuration_and_pdf_size_before_rendering() -> None:
    source = io.BytesIO()
    document = pdfium.PdfDocument.new()
    document.new_page(1_000, 1_000)
    document.save(source)
    document.close()

    source_bytes = source.getvalue()
    with pytest.raises(DecodeError, match='render_dpi_out_of_range'):
        decode_document(source_bytes, 'application/pdf', render_dpi=10000)
    source_bytes = source.getvalue()
    with pytest.raises(DecodeError, match='page_pixel_limit_exceeded'):
        decode_document(source_bytes, 'application/pdf', render_dpi=72, max_page_pixels=100)


def test_pdf_preflight_checks_all_pages_before_rendering(monkeypatch: pytest.MonkeyPatch) -> None:
    with io.BytesIO() as source:
        document = pdfium.PdfDocument.new()
        try:
            document.new_page(20, 20).close()
            document.new_page(30, 30).close()
            document.save(source)
        finally:
            document.close()
        data = source.getvalue()
    def unexpected_render(*_args, **_kwargs):
        pytest.fail("cumulative dimensions must be checked before the first render")

    monkeypatch.setattr(pdfium.PdfPage, "render", unexpected_render)
    with (
        pytest.raises(DecodeError, match="document_pixel_limit_exceeded"),
        open_decoded_document(data, "application/pdf", render_dpi=72, max_total_pixels=1_000),
    ):
        pytest.fail("pixel limit exceeded before consumer entry")


def test_pdf_stream_releases_render_before_next_page_and_on_early_exit(monkeypatch: pytest.MonkeyPatch) -> None:
    with io.BytesIO() as source:
        document = pdfium.PdfDocument.new()
        try:
            document.new_page(20, 30).close()
            document.new_page(30, 40).close()
            document.save(source)
        finally:
            document.close()
        data = source.getvalue()

    live_bitmaps = []
    original_render = pdfium.PdfPage.render

    def track_render(page, *args, **kwargs):
        bitmap = original_render(page, *args, **kwargs)
        live_bitmaps.append(bitmap)
        return bitmap

    monkeypatch.setattr(pdfium.PdfPage, "render", track_render)
    with open_decoded_document(data, "application/pdf", render_dpi=72) as document:
        assert document.page_count == 2
        assert not live_bitmaps
        page = next(document.pages)
        assert (page.index, page.width, page.height) == (1, 20, 30)
        assert len(live_bitmaps) == 1
        assert live_bitmaps[0].raw is None
    assert len(live_bitmaps) == 1
    assert list(document.pages) == []

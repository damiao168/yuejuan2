from __future__ import annotations

import io
import math
from collections.abc import Iterator
from contextlib import ExitStack, closing, contextmanager
from dataclasses import dataclass
from pathlib import Path
from threading import Lock

import pypdfium2 as pdfium
from edugrade_worker_runtime.images import (
    ImageDimensionsError,
    ImageHeaderError,
    open_image_header,
)
from PIL import Image, ImageOps

_IMAGE_FRAME_ERRORS = (EOFError, OSError, ValueError, Image.DecompressionBombError)
# PDFium 不支持多个线程同时调用，即使各自使用不同文档；模板读取也用这把锁。
PDFIUM_LOCK = Lock()


class DecodeError(RuntimeError):
    pass


@dataclass(frozen=True)
class DecodedPage:
    index: int
    png: bytes
    width: int
    height: int


@dataclass(frozen=True)
class DecodedDocument:
    pages: Iterator[DecodedPage]
    page_count: int
    content_type: str

    def consume_page(self, page_index: int) -> DecodedPage | None:
        # 配准与 OMR 只用一页，但保留整份文档的解码校验。其余页面编码后立即释放。
        selected = None
        for page in self.pages:
            if page.index == page_index:
                selected = page
            del page
        return selected


def decode_document(
    data: bytes,
    content_type: str,
    *,
    render_dpi: int = 300,
    max_pages: int = 500,
    max_page_pixels: int = 50_000_000,
    max_total_pixels: int = 1_000_000_000,
) -> tuple[list[DecodedPage], str]:
    with open_decoded_document(
        data, content_type, render_dpi=render_dpi, max_pages=max_pages,
        max_page_pixels=max_page_pixels, max_total_pixels=max_total_pixels,
    ) as document:
        return list(document.pages), document.content_type


@contextmanager
def open_decoded_document(
    data: bytes | Path,
    content_type: str,
    *,
    render_dpi: int = 300,
    max_pages: int = 500,
    max_page_pixels: int = 50_000_000,
    max_total_pixels: int = 1_000_000_000,
) -> Iterator[DecodedDocument]:
    # Worker 只读文件前缀来判型。PDFium 和 Pillow 直接打开路径，原件无需整体读入内存。
    if isinstance(data, Path):
        with data.open("rb") as source:
            prefix = source.read(5)
    else:
        prefix = data[:5]
    if not prefix:
        raise DecodeError("empty_document")
    _validate_limits(render_dpi, max_pages, max_page_pixels, max_total_pixels)
    if prefix.startswith(b"%PDF-"):
        with _open_pdf(data, render_dpi, max_pages, max_page_pixels, max_total_pixels) as document:
            yield document
        return
    with _open_image(data, prefix, content_type, max_pages, max_page_pixels, max_total_pixels) as document:
        yield document


def _encode_page(source: Image.Image, index: int, total_pixels: int, max_page_pixels: int, max_total_pixels: int) -> DecodedPage:
    with closing(ImageOps.exif_transpose(source)) as oriented:
        pixels = oriented.width * oriented.height
        if pixels <= 0 or pixels > max_page_pixels:
            raise DecodeError("page_pixel_limit_exceeded")
        if total_pixels + pixels > max_total_pixels:
            raise DecodeError("document_pixel_limit_exceeded")
        with closing(oriented.convert("RGB")) as image, io.BytesIO() as output:
            image.save(output, format="PNG", optimize=False)
            return DecodedPage(index=index, png=output.getvalue(), width=image.width, height=image.height)


def _validate_limits(render_dpi: int, max_pages: int, max_page_pixels: int, max_total_pixels: int) -> None:
    if not isinstance(render_dpi, int) or isinstance(render_dpi, bool) or not 36 <= render_dpi <= 600:
        raise DecodeError("render_dpi_out_of_range")
    if not isinstance(max_pages, int) or isinstance(max_pages, bool) or max_pages <= 0:
        raise DecodeError("page_limit_invalid")
    if not isinstance(max_page_pixels, int) or isinstance(max_page_pixels, bool) or max_page_pixels <= 0:
        raise DecodeError("page_pixel_limit_invalid")
    if not isinstance(max_total_pixels, int) or isinstance(max_total_pixels, bool) or max_total_pixels <= 0:
        raise DecodeError("document_pixel_limit_invalid")


@contextmanager
def _open_pdf(
    data: bytes | Path,
    render_dpi: int,
    max_pages: int,
    max_page_pixels: int,
    max_total_pixels: int,
) -> Iterator[DecodedDocument]:
    try:
        with PDFIUM_LOCK:
            document = pdfium.PdfDocument(data)
    except Exception as exc:
        raise DecodeError("invalid_pdf") from exc
    try:
        scale = render_dpi / 72.0
        try:
            with PDFIUM_LOCK:
                count = len(document)
                if count == 0 or count > max_pages:
                    raise DecodeError("pdf_page_limit_exceeded")
                _preflight_pdf(document, count, scale, max_page_pixels, max_total_pixels)
        except DecodeError:
            raise
        except Exception as exc:
            raise DecodeError("invalid_pdf") from exc
        with closing(_render_pdf_pages(document, count, scale, max_page_pixels, max_total_pixels)) as pages:
            yield DecodedDocument(pages, count, "application/pdf")
    finally:
        with PDFIUM_LOCK:
            document.close()


def _preflight_pdf(document: pdfium.PdfDocument, count: int, scale: float, max_page_pixels: int, max_total_pixels: int) -> None:
    # 上传前先检查整份 PDF。尺寸单位是 1/72 英寸，这一轮只读取页面尺寸，不分配渲染位图。
    total_pixels = 0
    for index in range(count):
        page = document[index]
        try:
            width_points, height_points = page.get_size()
        finally:
            page.close()
        pixels = math.ceil(width_points * scale) * math.ceil(height_points * scale)
        if pixels <= 0 or pixels > max_page_pixels:
            raise DecodeError("page_pixel_limit_exceeded")
        total_pixels += pixels
        if total_pixels > max_total_pixels:
            raise DecodeError("document_pixel_limit_exceeded")


def _render_pdf_pages(
    document: pdfium.PdfDocument, count: int, scale: float, max_page_pixels: int, max_total_pixels: int,
) -> Iterator[DecodedPage]:
    total_pixels = 0
    for index in range(count):
        try:
            # Pillow 图像可能共享 PDFium 位图；释放每页资源后再解锁，随后可并行上传。
            with (
                PDFIUM_LOCK,
                closing(document[index]) as page,
                closing(page.render(scale=scale, rotation=0, rev_byteorder=True)) as bitmap,
                closing(bitmap.to_pil()) as image,
            ):
                decoded = _encode_page(image, index + 1, total_pixels, max_page_pixels, max_total_pixels)
        except DecodeError:
            raise
        except Exception as exc:
            raise DecodeError("invalid_pdf") from exc
        total_pixels += decoded.width * decoded.height
        yield decoded
        del decoded


@contextmanager
def _open_image(
    data: bytes | Path,
    prefix: bytes,
    content_type: str,
    max_pages: int,
    max_page_pixels: int,
    max_total_pixels: int,
) -> Iterator[DecodedDocument]:
    tiff_expected = content_type in {"image/tiff", "image/tif"} or prefix.startswith((b"II*\x00", b"MM\x00*"))
    with ExitStack() as resources:
        try:
            source = resources.enter_context(open_image_header(data, max_pixels=max_page_pixels, strict_metadata=True))
        except ImageDimensionsError as exc:
            raise DecodeError("page_pixel_limit_exceeded") from exc
        except (OSError, ImageHeaderError, UserWarning) as exc:
            raise DecodeError("invalid_tiff" if tiff_expected else "unsupported_or_invalid_image") from exc
        is_tiff = (source.format or "").upper() == "TIFF"
        error_code = "invalid_tiff" if is_tiff or tiff_expected else "unsupported_or_invalid_image"
        try:
            frame_count = getattr(source, "n_frames", 1)
            if frame_count <= 0 or frame_count > max_pages:
                raise DecodeError("image_frame_limit_exceeded")
            _preflight_image(source, frame_count, max_page_pixels, max_total_pixels)
        except _IMAGE_FRAME_ERRORS as exc:
            raise DecodeError(error_code) from exc
        detected = "image/tiff" if is_tiff else Image.MIME.get(source.format or "", "image/unknown")
        with closing(_encode_image_pages(source, frame_count, max_page_pixels, max_total_pixels, error_code)) as pages:
            yield DecodedDocument(pages, frame_count, detected)


def _preflight_image(source: Image.Image, frame_count: int, max_page_pixels: int, max_total_pixels: int) -> None:
    total_pixels = 0
    for index in range(frame_count):
        source.seek(index)
        pixels = source.width * source.height
        if pixels <= 0 or pixels > max_page_pixels:
            raise DecodeError("page_pixel_limit_exceeded")
        total_pixels += pixels
        if total_pixels > max_total_pixels:
            raise DecodeError("document_pixel_limit_exceeded")
    # 末帧损坏也要在上传前报错。用同一个 Pillow 对象逐帧验证，避免累计保留位图。
    for index in range(frame_count):
        source.seek(index)
        source.load()


def _encode_image_pages(
    source: Image.Image, frame_count: int, max_page_pixels: int, max_total_pixels: int, error_code: str,
) -> Iterator[DecodedPage]:
    total_pixels = 0
    for index in range(frame_count):
        try:
            source.seek(index)
            source.load()
        except _IMAGE_FRAME_ERRORS as exc:
            raise DecodeError(error_code) from exc
        # Pillow 将下一帧读入同一个对象。编码时只持有当前帧，上传后再定位下一帧。
        page = _encode_page(source, index + 1, total_pixels, max_page_pixels, max_total_pixels)
        total_pixels += page.width * page.height
        yield page
        del page

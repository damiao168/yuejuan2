from __future__ import annotations

import base64
import hashlib
import io
import tempfile
from http.client import HTTPResponse
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import Mock, patch

import pypdfium2 as pdfium
import pytest
from edugrade_worker_runtime import (
    ResponseTooLarge,
    ResponseValidationError,
    TaskLeaseContext,
)
from page_processing import api
from page_processing import runner as runner_module
from page_processing.api import APIError, Client
from page_processing.config import Config
from page_processing.runner import Runner

LEASE = TaskLeaseContext("task", "lease", "page-processing", "worker-1")


class BoundedResponse(io.BytesIO):
    def __init__(self, data: bytes, headers: dict[str, str] | None = None) -> None:
        super().__init__(data)
        self.headers = headers or {}
        self.read_count = 0

    def read(self, size: int = -1) -> bytes:
        assert 0 < size <= 64 * 1024
        self.read_count += 1
        return super().read(size)


def content_digest(data: bytes) -> str:
    encoded = base64.b64encode(hashlib.sha256(data).digest()).decode("ascii")
    return f"sha-256=:{encoded}:"


def make_client() -> Client:
    return Client("http://api", "demo", "worker", "secret", token="token")


def test_streamed_download_verifies_chunks_and_removes_file_after_abort(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(tempfile, "tempdir", str(tmp_path))
    data = b"0123456789" * 20_000
    response = BoundedResponse(data, {"Content-Length": str(len(data)), "Content-Digest": content_digest(data)})
    with (
        patch.object(api, "_open_request", return_value=response),
        pytest.raises(RuntimeError, match="consumer stopped"),
        make_client().download_to_tempfile("/source", lease=LEASE) as source,
    ):
        assert response.closed and response.read_count > 3
        assert source.read_bytes() == data
        raise RuntimeError("consumer stopped")
    assert list(tmp_path.iterdir()) == []


@pytest.mark.parametrize(
    ("headers", "data", "expected", "was_read"),
    [
        ({"Content-Length": "-1"}, b"abc", ResponseValidationError, False),
        ({"Content-Length": "6"}, b"abc", ResponseTooLarge, False),
        ({}, b"abcde", ResponseTooLarge, True),
        ({"Content-Length": "2"}, b"abc", ResponseValidationError, True),
    ],
)
def test_streamed_download_rejects_size_and_cleans_partial_files(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, headers: dict[str, str], data: bytes,
    expected: type[Exception], was_read: bool,
) -> None:
    monkeypatch.setattr(tempfile, "tempdir", str(tmp_path))
    monkeypatch.setattr(api, "MAX_DOCUMENT_RESPONSE_BYTES", 4)
    response = BoundedResponse(data, headers)
    with (
        patch.object(api, "_open_request", return_value=response),
        pytest.raises(APIError, match="source_download_failed") as caught,
        make_client().download_to_tempfile("/source", lease=LEASE),
    ):
        pytest.fail("download did not verify the response")
    assert isinstance(caught.value.__cause__, expected)
    assert bool(response.read_count) == was_read and response.closed
    assert list(tmp_path.iterdir()) == []


@pytest.mark.parametrize(
    ("wire", "expected"),
    [
        (b"Content-Length: 4\r\n\r\nabc", ConnectionError),
        (b"Transfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n", ConnectionError),
        (b"Content-Length: 3\r\nContent-Digest: invalid\r\n\r\nabc", ResponseValidationError),
        (f"Content-Length: 3\r\nContent-Digest: {content_digest(b'abc')}\r\n\r\nabd".encode(), ResponseValidationError),
        (b"Content-Length: 3\r\nContent-Digest: a\r\nContent-Digest: b\r\n\r\nabc", ResponseValidationError),
    ],
)
def test_streamed_download_rejects_invalid_wire_response(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, wire: bytes, expected: type[Exception],
) -> None:
    monkeypatch.setattr(tempfile, "tempdir", str(tmp_path))
    response = HTTPResponse(SimpleNamespace(makefile=lambda _mode: io.BytesIO(b"HTTP/1.1 200 OK\r\n" + wire)))
    response.begin()
    with (
        patch.object(api, "_open_request", return_value=response),
        pytest.raises(APIError, match="source_download_failed") as caught,
        make_client().download_to_tempfile("/source", lease=LEASE),
    ):
        pytest.fail("download yielded an incomplete or corrupted file")
    assert isinstance(caught.value.__cause__, expected)
    assert response.closed and list(tmp_path.iterdir()) == []


@pytest.mark.parametrize("task_type", ["capture_file_decode", "layout"])
def test_worker_opens_pdfium_path_and_deletes_inputs_after_each_document(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, task_type: str,
) -> None:
    monkeypatch.setattr(tempfile, "tempdir", str(tmp_path))
    output = io.BytesIO()
    with pdfium.PdfDocument.new() as pdf:
        pdf.new_page(128, 96).close()
        pdf.save(output)
    data = output.getvalue()
    client = make_client()
    runner = Runner(client, Config("http://api", "demo", "worker", "secret", "worker-1"))
    opened: list[Path] = []
    original_open = pdfium.PdfDocument

    def open_pdf(input_path: Path):
        assert isinstance(input_path, Path) and input_path.is_file()
        assert all(not previous.exists() for previous in opened)
        opened.append(input_path)
        return original_open(input_path)

    def downloaded_response(_request, *, timeout: float) -> BoundedResponse:
        assert timeout == 120
        assert all(not previous.exists() for previous in opened)
        return BoundedResponse(data, {"Content-Digest": content_digest(data)})

    completed = Mock()

    def upload(*args, lease: TaskLeaseContext) -> dict[str, str]:
        assert opened[-1].is_file() and args[-1].startswith(b"\x89PNG")
        return {"id": "asset", "hash_sha256": "hash"}

    monkeypatch.setattr(pdfium, "PdfDocument", open_pdf)
    monkeypatch.setattr(api, "_open_request", downloaded_response)
    monkeypatch.setattr(runner_module, "detect_barcodes", lambda _data, *, max_pixels: [])
    monkeypatch.setattr(client, "upload_page", upload)
    monkeypatch.setattr(client, "upload_asset", upload)
    monkeypatch.setattr(client, "complete", completed)
    monkeypatch.setattr(client, "complete_paper_import_decode", completed)
    payload = {"exam_id": "exam", "download_url": "/source", "capture_file_id": "file", "paper_import_id": "import", "render_dpi": 72}
    payload["documents"] = [
        {"source_id": f"source-{index}", "document_index": index, "download_url": "/source", "render_dpi": 72}
        for index in range(2)
    ]
    task = {"id": "task", "lease_token": "lease", "task_type": task_type, "source_type": "paper_import_job", "payload": payload}
    if task_type == "layout":
        runner._process_paper_import_decode(task, LEASE)
        assert len(opened) == 2
    else:
        runner._process_capture(task, LEASE)
        assert len(opened) == 1
    completed.assert_called_once()
    assert list(tmp_path.iterdir()) == []

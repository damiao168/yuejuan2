from __future__ import annotations

import hashlib
import io
import json
import re
import threading
import traceback
from concurrent.futures import ThreadPoolExecutor
from datetime import UTC, datetime, timedelta
from email.message import Message
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from tempfile import TemporaryDirectory
from urllib import error
from urllib.parse import urlsplit

import pytest
from edugrade_worker_runtime import TaskLeaseContext, download_tickets
from page_processing import api
from page_processing.config import Config
from page_processing.runner import Runner
from PIL import Image

LEASE = TaskLeaseContext("task-id", "lease-token", "page-processing", "instance", trace_id="a" * 32)

FILE_ID = "dc52db26-18d6-4904-bb61-9589d725373e"
GATEWAY = "https://gateway.example"
DOWNLOAD = f"/api/v1/files/{FILE_ID}/download"
TICKET_PATH = f"/api/v1/internal/worker/files/{FILE_ID}/download-ticket"
CONTENT = b"verified source"
SIGNED_PATH = "/test-bucket/object?X-Amz-Signature=synthetic-signature"


class Response(io.BytesIO):
    status = 200

    def __init__(self, body: bytes, **headers: str) -> None:
        super().__init__(body)
        self.headers = Message()
        for name, value in headers.items():
            self.headers[name.replace("_", "-")] = value


def ticket(origin: str, **overrides: object) -> Response:
    body = {
        "url": origin + SIGNED_PATH,
        "size_bytes": len(CONTENT),
        "sha256": hashlib.sha256(CONTENT).hexdigest(),
        "expires_at": (datetime.now(UTC) + timedelta(seconds=90)).isoformat(),
        **overrides,
    }
    return Response(json.dumps(body).encode(), Content_Type="application/json")


def client(monkeypatch: pytest.MonkeyPatch, origin: str | None = "https://objects.example") -> api.Client:
    monkeypatch.setenv("EDUGRADE_ENV", "development")
    monkeypatch.delenv("EDUGRADE_WORKER_OBJECT_CA_FILE", raising=False)
    if origin is None:
        monkeypatch.delenv("EDUGRADE_WORKER_OBJECT_ORIGIN", raising=False)
    else:
        monkeypatch.setenv("EDUGRADE_WORKER_OBJECT_ORIGIN", origin)
    return api.Client(GATEWAY, "demo", "worker", "test-only", token="gateway-token")


@pytest.mark.parametrize("spool", [False, True])
def test_ticket_download_is_bound_to_lease_and_verified_before_consumption(monkeypatch: pytest.MonkeyPatch, spool: bool) -> None:
    worker = client(monkeypatch)
    paths: list[str] = []

    def gateway(req, *, timeout):
        paths.append(req.full_url)
        assert req.method == "POST" and req.data is None
        headers = {key.lower(): value for key, value in req.header_items()}
        assert re.fullmatch(r"[0-9a-f]{32}", headers.pop("x-request-id"))
        assert headers == {
            "accept": "application/json", "authorization": "Bearer gateway-token",
            "x-trace-id": LEASE.trace_id,
            "x-edugrade-worker-task-id": "task-id", "x-edugrade-worker-lease-token": "lease-token",
            "x-edugrade-worker-service": "page-processing", "x-edugrade-worker-instance-id": "instance",
        }
        return ticket("https://objects.example")

    def object_storage(req, *, timeout):
        paths.append(req.full_url)
        assert req.method == "GET" and req.data is None
        assert {key.lower(): value for key, value in req.header_items()} == {"accept-encoding": "identity"}
        return Response(CONTENT, Content_Length=str(len(CONTENT)))

    monkeypatch.setattr(worker, "_open", gateway)
    monkeypatch.setattr(worker._file_downloads, "_object_open", object_storage)
    if spool:
        with worker.download_to_tempfile(DOWNLOAD, lease=LEASE) as path:
            assert path.read_bytes() == CONTENT
        assert not path.exists()
    else:
        assert worker.download(DOWNLOAD, lease=LEASE) == CONTENT
    assert paths == [GATEWAY + TICKET_PATH, "https://objects.example" + SIGNED_PATH]


def test_overlapping_runner_heartbeat_preserves_ticket_stream_and_result_capabilities(monkeypatch: pytest.MonkeyPatch) -> None:
    worker = client(monkeypatch)
    layout_waiting = threading.Event()
    correction_heartbeating = threading.Event()
    layout_renewed = threading.Event()
    correction_finished = threading.Event()
    other = TaskLeaseContext("correction-task", "correction-lease", "page-processing", "correction-worker", trace_id="b" * 32)
    runners = [
        Runner(worker, Config(GATEWAY, "demo", "worker", "test-only", lease.worker_id, heartbeat_interval=0.01))
        for lease in (LEASE, other)
    ]
    source = io.BytesIO()
    with Image.new("RGB", (32, 32), "white") as image:
        image.save(source, "PNG")
    png = source.getvalue()
    tasks = {
        LEASE.worker_id: {
            "id": LEASE.task_id, "lease_token": LEASE.lease_token, "task_type": "layout", "source_type": "paper_import_job",
            "payload": {"exam_id": "exam", "paper_import_id": "import", "documents": [
                {"source_id": "paper", "document_index": 0, "download_url": DOWNLOAD, "content_type": "image/png"},
            ]},
        },
        other.worker_id: {
            "id": other.task_id, "lease_token": other.lease_token, "task_type": "page_registration_correction_preview",
            "payload": {"correction_id": "correction", "source_download_url": "/correction-source"},
        },
    }
    layout_paths = {
        f"/api/v1/internal/worker/tasks/{LEASE.task_id}/heartbeat", TICKET_PATH, "/api/v1/files",
        "/api/v1/internal/paper-imports/import/decode-result",
    }
    layout_progress: list[dict] = []
    terminal_paths: list[str] = []
    request_ids: list[str] = []

    def gateway(req, *, timeout):
        path = urlsplit(req.full_url).path
        payload = json.loads(req.data) if isinstance(req.data, bytes) else {}
        headers = {key.lower(): value for key, value in req.header_items()}
        request_ids.append(headers["x-request-id"])
        if path.endswith("/tasks/claim"):
            assert not any(key.startswith("x-edugrade-worker-") for key in headers)
            assert payload["limit"] == 1
            assert "x-trace-id" not in headers
            trace_id = LEASE.trace_id if payload["worker_instance_id"] == LEASE.worker_id else other.trace_id
            result = {"tasks": [tasks[payload["worker_instance_id"]]]}
            return Response(json.dumps(result).encode(), Content_Type="application/json", X_Trace_ID=trace_id)
        else:
            expected = LEASE if path in layout_paths else other
            assert headers["x-trace-id"] == expected.trace_id
            assert {key: value for key, value in headers.items() if key.startswith("x-edugrade-worker-")} == {
                key.lower(): value for key, value in expected.capability_headers().items()
            }
            if path.endswith("/heartbeat"):
                assert payload["lease_token"] == expected.lease_token
                if expected == LEASE:
                    layout_progress.append(payload["progress"])
                    if correction_heartbeating.is_set():
                        layout_renewed.set()
                else:
                    correction_heartbeating.set()
                    assert layout_renewed.wait(3)
            elif path == TICKET_PATH:
                return ticket("https://objects.example", size_bytes=len(png), sha256=hashlib.sha256(png).hexdigest())
            elif path == "/correction-source":
                raise error.HTTPError(req.full_url, 503, "source unavailable", {}, io.BytesIO())
            elif path == "/api/v1/files":
                return Response(b'{"file":{"id":"asset","hash_sha256":"hash"}}', Content_Type="application/json")
            elif path.endswith(("/decode-result", "/failure")):
                assert (payload["task_id"], payload["lease_token"]) == (expected.task_id, expected.lease_token)
                terminal_paths.append(path)
            else:
                pytest.fail(f"unexpected gateway path {path}")
            result = {}
        return Response(json.dumps(result).encode(), Content_Type="application/json")

    def object_storage(req, *, timeout):
        assert {key.lower() for key, _ in req.header_items()} == {"accept-encoding"}
        layout_waiting.set()
        assert correction_finished.wait(5)
        return Response(png, Content_Length=str(len(png)))

    monkeypatch.setattr(api, "_open_request", gateway)
    monkeypatch.setattr(worker._file_downloads, "_object_open", object_storage)
    # 资料流等待时发起另一份任务的心跳，再由资料任务后台续租。其后的失败和成功回写各用原租约。
    with ThreadPoolExecutor(max_workers=1) as pool:
        layout = pool.submit(runners[0].run_once)
        try:
            assert layout_waiting.wait(3)
            assert runners[1].run_once() == 1
        finally:
            correction_finished.set()
        assert layout.result(timeout=5) == 1
    assert terminal_paths == [
        "/api/v1/internal/page-registration-corrections/correction/failure",
        "/api/v1/internal/paper-imports/import/decode-result",
    ]
    assert any(progress.get("phase") == "uploading" for progress in layout_progress)
    assert len(request_ids) == len(set(request_ids))


@pytest.mark.parametrize(("status", "code", "fallback"), [
    (501, "file_download_ticket_unavailable", True), (404, "route_not_found", True),
    (404, "file_not_found", False), (501, "not_implemented", False),
    (401, "unauthenticated", False), (403, "worker_scope_forbidden", False),
    (409, "file_inactive", False), (502, "object_storage_failed", False),
])
def test_ticket_response_fallback_is_explicit(monkeypatch: pytest.MonkeyPatch, status: int, code: str, fallback: bool) -> None:
    worker = client(monkeypatch)
    calls = []

    def gateway(req, *, timeout):
        calls.append(req.method)
        if req.method == "POST":
            response = Response(json.dumps({"error": {"code": code}}).encode(), Content_Type="application/json")
            raise error.HTTPError(req.full_url, status, "fixture", response.headers, response)
        assert fallback
        return Response(CONTENT)

    monkeypatch.setattr(worker, "_open", gateway)
    if fallback:
        assert worker.download(DOWNLOAD, lease=LEASE) == CONTENT
        assert calls == ["POST", "GET"]
    else:
        with pytest.raises(api.APIError) as raised:
            worker.download(DOWNLOAD, lease=LEASE)
        assert raised.value.status_code == status
        assert calls == ["POST"]


@pytest.mark.parametrize("overrides", [
    {"url": "https://different.example" + SIGNED_PATH},
    {"url": "https://objects.example:0" + SIGNED_PATH},
    {"url": "http://objects.example" + SIGNED_PATH},
    {"url": "https://objects.example@different.example" + SIGNED_PATH},
    {"sha256": "not-a-digest"}, {"size_bytes": True}, {"size_bytes": 100 * 1024 * 1024 + 1},
    {"expires_at": "2033-11-23T10:00:00Z"},
])
def test_invalid_ticket_stops_before_object_get(monkeypatch: pytest.MonkeyPatch, overrides: dict[str, object]) -> None:
    worker = client(monkeypatch)
    calls = []

    def gateway(req, *, timeout):
        calls.append(req.method)
        return ticket("https://objects.example", **overrides)

    def object_storage(*args, **kwargs):
        pytest.fail("invalid ticket reached object storage")

    monkeypatch.setattr(worker, "_open", gateway)
    monkeypatch.setattr(worker._file_downloads, "_object_open", object_storage)
    with pytest.raises(api.APIError) as raised:
        worker.download(DOWNLOAD, lease=LEASE)
    assert "synthetic-signature" not in str(raised.value.__cause__)
    assert calls == ["POST"]


@pytest.mark.parametrize(("payload", "headers"), [
    (b"corrupted data!", {}), (CONTENT[:-1], {}), (CONTENT + b"!", {}),
    (CONTENT, {"Content-Length": "25"}), (CONTENT, {"Content-Encoding": "gzip"}),
    (CONTENT, {"Content-Range": "bytes 0-14/17"}),
])
def test_invalid_direct_response_never_returns_partial_file_or_fallback(monkeypatch: pytest.MonkeyPatch, tmp_path: Path, payload: bytes, headers: dict[str, str]) -> None:
    worker = client(monkeypatch)
    calls = []
    monkeypatch.setattr(api, "TemporaryDirectory", lambda **kwargs: TemporaryDirectory(dir=tmp_path, **kwargs))

    def gateway(req, *, timeout):
        calls.append(req.method)
        return ticket("https://objects.example")

    monkeypatch.setattr(worker, "_open", gateway)
    monkeypatch.setattr(worker._file_downloads, "_object_open", lambda req, timeout: Response(payload, **headers))
    with pytest.raises(api.APIError), worker.download_to_tempfile(DOWNLOAD, lease=LEASE):
        pytest.fail("unverified file left the download context")
    assert list(tmp_path.iterdir()) == []
    assert calls == ["POST"]


def test_expired_ticket_only_requests_fresh_capability_once(monkeypatch: pytest.MonkeyPatch) -> None:
    worker = client(monkeypatch)
    calls = []
    expired = (datetime.now(UTC) - timedelta(seconds=1)).isoformat()

    def gateway(req, *, timeout):
        calls.append(req.method)
        return ticket("https://objects.example", expires_at=expired)

    monkeypatch.setattr(worker, "_open", gateway)
    monkeypatch.setattr(worker._file_downloads, "_object_open", lambda *args, **kwargs: pytest.fail("expired ticket was used"))
    with pytest.raises(api.APIError):
        worker.download(DOWNLOAD, lease=LEASE)
    assert calls == ["POST", "POST"]


def test_object_error_never_retries_gateway_or_logs_signed_url(monkeypatch: pytest.MonkeyPatch) -> None:
    worker = client(monkeypatch)
    calls = []

    def gateway(req, *, timeout):
        calls.append(req.method)
        return ticket("https://objects.example")

    def object_storage(req, *, timeout):
        raise error.HTTPError(req.full_url, 403, "fixture rejected the ticket", {}, io.BytesIO())

    monkeypatch.setattr(worker, "_open", gateway)
    monkeypatch.setattr(worker._file_downloads, "_object_open", object_storage)
    with pytest.raises(api.APIError) as raised:
        worker.download(DOWNLOAD, lease=LEASE)
    assert "synthetic-signature" not in "".join(traceback.format_exception(raised.value))
    assert calls == ["POST"]


@pytest.mark.parametrize(("path", "origin", "scoped"), [
    (DOWNLOAD, None, True), (DOWNLOAD, "https://objects.example", False),
    (DOWNLOAD + "?selected=true", "https://objects.example", True),
    ("/api/v1/internal/answer-segments/seg-1/image", "https://objects.example", True),
])
def test_disabled_unscoped_or_special_download_uses_existing_gateway_path(monkeypatch: pytest.MonkeyPatch, path: str, origin: str | None, scoped: bool) -> None:
    worker = client(monkeypatch, origin)

    def gateway(req, *, timeout):
        assert req.full_url == GATEWAY + path and req.method == "GET"
        return Response(CONTENT)

    monkeypatch.setattr(worker, "_open", gateway)
    assert worker.download(path, lease=LEASE if scoped else None) == CONTENT


def test_object_http_opener_ignores_proxy_and_rejects_redirect(monkeypatch: pytest.MonkeyPatch) -> None:
    requests = []

    class Objects(BaseHTTPRequestHandler):
        def do_GET(self) -> None:
            requests.append((self.path, self.headers))
            self.send_response(302)
            self.send_header("Location", "/should-not-be-contacted")
            self.end_headers()

        def log_message(self, *_: object) -> None:
            pass

    with ThreadingHTTPServer(("127.0.0.1", 0), Objects) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            monkeypatch.setenv("http_proxy", "http://127.0.0.1:1")
            monkeypatch.setenv("no_proxy", "")
            origin = f"http://127.0.0.1:{server.server_port}"
            worker = client(monkeypatch, origin)
            monkeypatch.setattr(worker, "_open", lambda req, timeout: ticket(origin))
            with pytest.raises(api.APIError) as raised:
                worker.download(DOWNLOAD, lease=LEASE)
            assert "synthetic-signature" not in str(raised.value.__cause__)
        finally:
            server.shutdown()
            thread.join(timeout=5)
    assert len(requests) == 1
    path, headers = requests[0]
    assert path == SIGNED_PATH
    assert "Authorization" not in headers and "Cookie" not in headers and "X-EduGrade-Worker-Lease-Token" not in headers


def test_production_object_origin_requires_tls_and_loads_pinned_ca(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    monkeypatch.setenv("EDUGRADE_ENV", "production")
    monkeypatch.setenv("EDUGRADE_WORKER_OBJECT_ORIGIN", "http://127.0.0.1:9000")
    with pytest.raises(ValueError, match="pinned HTTPS origin"):
        download_tickets.WorkerFileDownloads()

    monkeypatch.setenv("EDUGRADE_WORKER_OBJECT_ORIGIN", "https://objects.example:9000")
    ca_path = tmp_path / "fixture-ca.crt"
    monkeypatch.setenv("EDUGRADE_WORKER_OBJECT_CA_FILE", str(ca_path))
    with pytest.raises(ValueError, match="EDUGRADE_WORKER_OBJECT_CA_FILE could not be loaded"):
        download_tickets.WorkerFileDownloads()

from __future__ import annotations

import io
import json
import threading
import traceback
from base64 import b64encode
from datetime import UTC, datetime, timedelta
from email import policy
from email.parser import BytesParser
from hashlib import sha256
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.error import HTTPError

import pytest
from edugrade_worker_runtime import TaskLeaseContext
from edugrade_worker_runtime.gateway import open_gateway_request
from image_quality.api import APIError, EduGradeImageQualityClient
from image_quality.config import EngineConfig
from image_quality.runner import ImageQualityRunner

LEASE = TaskLeaseContext("task-1", "lease-1", "image-quality-worker", "worker-1")
CLAIM_PATH = "/api/v1/internal/worker/tasks/claim"
GATEWAY = "http://api:8080"
OBJECT_ORIGIN = "https://objects.example"
UPLOAD_INTENT = "/api/v1/internal/worker/files/upload-intent"
LEGACY_SLOT = "/api/v1/internal/image-quality/runs/run-1/normalized-assets"
UPLOAD_FILE_ID = "00000000-0000-4000-8000-000000000002"
COMMIT_UPLOAD = f"/api/v1/internal/worker/files/{UPLOAD_FILE_ID}/commit"
SIGNED_UPLOAD_PATH = "/private/normalized.png?X-Amz-Signature=synthetic-upload-signature"
NORMALIZED_PNG = b"\x89PNG\r\n\x1a\n\x00"
NORMALIZED_SHA = sha256(NORMALIZED_PNG).hexdigest()
UPLOAD_HEADERS = {
    "content-type": "image/png",
    "content-length": str(len(NORMALIZED_PNG)),
    "if-none-match": "*",
    "x-amz-checksum-sha256": b64encode(bytes.fromhex(NORMALIZED_SHA)).decode("ascii"),
}
UPLOAD_METADATA = {
    "content_type": "image/png", "byte_size": len(NORMALIZED_PNG), "sha256": NORMALIZED_SHA,
    "pixel_width": 2, "pixel_height": 3,
}
UPLOAD_JOB = {"submission_page_id": "page-1", "submission_id": "submission-1", "exam_id": "exam-1"}
UPLOAD_LEASE = TaskLeaseContext("task-1", "lease-1", "image-quality-worker", "worker-1", trace_id="a" * 32)


def activated_task() -> dict:
    return {
        "id": "task-2",
        "queue_name": "image-quality",
        "task_type": "image_quality",
        "source_type": "image_quality_run",
        "source_id": "run-2",
        "status": "running",
        "worker_service": "image-quality-worker",
        "worker_instance_id": "worker-2",
        "lease_token": "lease-2",
        "lease_expires_at": "2026-11-28T08:00:00Z",
        "attempt_count": 3,
        "payload": {
            "run_id": "run-2",
            "exam_id": "exam-2",
            "submission_id": "submission-2",
            "submission_page_id": "page-2",
            "page_no": 2,
            "source_file_asset_id": "source-2",
            "source_sha256": "sha256:source-2",
            "download_url": "/api/v1/files/source-2/download",
            "profile_name": "opencv-default",
            "profile_version": "v2",
            "profile_config_hash": "sha256:profile",
            "metric_schema_version": "image-quality-metrics-v2",
            "report_schema_version": "image-quality-report-v2",
        },
    }


def json_response(payload, *, trace_id=None) -> io.BytesIO:
    response = io.BytesIO(json.dumps(payload).encode())
    response.headers = {"Content-Type": "application/json"}
    if trace_id is not None:
        response.headers["X-Trace-ID"] = trace_id
    return response


def upload_ticket(origin: str) -> dict:
    return {
        "file_id": UPLOAD_FILE_ID,
        "upload_url": origin + SIGNED_UPLOAD_PATH,
        "upload_method": "PUT",
        "upload_headers": {**UPLOAD_HEADERS},
        "expires_at": (datetime.now(UTC) + timedelta(seconds=90)).isoformat(),
        "expected_sha256": NORMALIZED_SHA,
    }


def upload_client(monkeypatch, origin: str | None = OBJECT_ORIGIN) -> EduGradeImageQualityClient:
    monkeypatch.setenv("EDUGRADE_ENV", "test")
    monkeypatch.delenv("EDUGRADE_WORKER_OBJECT_CA_FILE", raising=False)
    if origin is None:
        monkeypatch.delenv("EDUGRADE_WORKER_OBJECT_ORIGIN", raising=False)
    else:
        monkeypatch.setenv("EDUGRADE_WORKER_OBJECT_ORIGIN", origin)
    return EduGradeImageQualityClient(GATEWAY, "demo", "worker", "test-only", token="worker-token")


def assert_upload_gateway_request(req, path: str, lease: TaskLeaseContext, payload: dict) -> None:
    assert (req.get_method(), req.full_url) == ("POST", GATEWAY + path)
    assert json.loads(req.data) == {**payload, "lease_token": lease.lease_token}
    headers = {name.lower(): value for name, value in req.header_items()}
    assert headers["authorization"] == "Bearer worker-token"
    assert headers["x-trace-id"] == lease.trace_id
    assert {name: value for name, value in headers.items() if name.startswith("x-edugrade-worker-")} == {
        "x-edugrade-worker-task-id": lease.task_id,
        "x-edugrade-worker-lease-token": lease.lease_token,
        "x-edugrade-worker-service": lease.worker_service,
        "x-edugrade-worker-instance-id": lease.worker_id,
    }


def test_result_401_refreshes_session_and_keeps_lease(monkeypatch) -> None:
    client = EduGradeImageQualityClient("http://api:8080", "demo", "worker", "test-only", "expired")
    denied = io.BytesIO()
    sends = []

    def send(req, *, timeout):
        headers = {key.lower(): value for key, value in req.header_items()}
        sends.append((req.full_url, headers, req.data, timeout))
        if len(sends) == 1:
            raise HTTPError(req.full_url, 401, "Unauthorized", {}, denied)
        if len(sends) == 2:
            return json_response({"access_token": "refreshed"})
        return json_response({})

    monkeypatch.setattr("image_quality.api._open_request", send)
    client.submit_result("run-1", LEASE, {"status": "completed"})

    before, login, after = sends
    assert denied.closed and login[0].endswith("/auth/token") and login[3] == 10
    assert "authorization" not in login[1] and "x-edugrade-worker-lease-token" not in login[1]
    assert before[1]["x-edugrade-worker-lease-token"] == LEASE.lease_token
    assert before[1]["authorization"] == "Bearer expired"
    assert after[1] == {**before[1], "authorization": "Bearer refreshed"}
    assert after[0] == before[0] and after[2:] == before[2:]


def test_claim_maps_activated_task_to_existing_job_shape(monkeypatch) -> None:
    task = activated_task()
    task["trace_id"] = "e" * 32

    def open_gateway(req, *, timeout):
        assert req.full_url == "http://api:8080" + CLAIM_PATH
        assert req.get_method() == "POST"
        assert json.loads(req.data) == {
            "queue_name": "image-quality",
            "worker_service": "image-quality-worker",
            "worker_instance_id": "worker-2",
            "limit": 1,
            "lease_seconds": 300,
        }
        return json_response({"tasks": [task]}, trace_id="d" * 32)

    monkeypatch.setattr("image_quality.api._open_request", open_gateway)
    client = EduGradeImageQualityClient("http://api:8080", "demo", "worker", "secret", token="worker-token")

    assert client.claim_jobs("worker-2", 1, 300) == [{
        "runtime_task_id": "task-2",
        "lease_token": "lease-2",
        "lease_expires_at": "2026-11-28T08:00:00Z",
        "attempt_no": 3,
        "run_id": "run-2",
        "exam_id": "exam-2",
        "submission_id": "submission-2",
        "submission_page_id": "page-2",
        "page_no": 2,
        "source_file_asset_id": "source-2",
        "source_sha256": "sha256:source-2",
        "download_url": "/api/v1/files/source-2/download",
        "profile": {
            "name": "opencv-default",
            "version": "v2",
            "config_hash": "sha256:profile",
            "metric_schema_version": "image-quality-metrics-v2",
            "report_schema_version": "image-quality-report-v2",
        },
        "trace_id": "e" * 32,
    }]


@pytest.mark.parametrize(
    ("status", "message"),
    [("leased", "did not activate"), ("running", "invalid source metadata")],
)
def test_runner_rejects_unactivated_claim_without_a_second_request(monkeypatch, status, message) -> None:
    task = activated_task()
    task["status"] = status
    del task["payload"]["exam_id"]
    requests = []

    def open_gateway(req, *, timeout):
        requests.append(req.full_url)
        return json_response({"tasks": [task]})

    monkeypatch.setattr("image_quality.api._open_request", open_gateway)
    client = EduGradeImageQualityClient("http://api:8080", "demo", "worker", "secret", token="worker-token")
    runner = ImageQualityRunner(client, EngineConfig(worker_instance_id="worker-2"))

    # 旧网关可能已经发出原始租约。立即停止本轮处理，后续请求由正常轮询调度。
    with pytest.raises(APIError, match=message):
        runner.run_once()

    assert requests == ["http://api:8080" + CLAIM_PATH]


def test_claim_accepts_empty_generic_task_list(monkeypatch) -> None:
    monkeypatch.setattr("image_quality.api._open_request", lambda *_args, **_kwargs: json_response({"tasks": []}))
    client = EduGradeImageQualityClient("http://api:8080", "demo", "worker", "secret", token="worker-token")

    assert client.claim_jobs("worker-2", 1, 300) == []


def test_mixed_claim_preserves_valid_activated_job(monkeypatch) -> None:
    valid = activated_task()
    invalid = {**valid, "id": "unactivated", "status": "leased"}
    monkeypatch.setattr(
        "image_quality.api._open_request",
        lambda *_args, **_kwargs: json_response({"tasks": [invalid, valid]}),
    )
    client = EduGradeImageQualityClient("http://api:8080", "demo", "worker", "secret", token="worker-token")

    job, = client.claim_jobs("worker-2", 2, 300)
    assert job["runtime_task_id"] == valid["id"]
    assert job["lease_token"] == valid["lease_token"]


def test_download_rejects_cross_origin_url_before_sending_worker_token() -> None:
    client = EduGradeImageQualityClient(
        "http://api-gateway:8080", "demo", "worker", "secret", token="worker-token"
    )

    with pytest.raises(APIError, match="configured API origin"):
        client.download("https://attacker.invalid/collect", LEASE)


def test_unconfigured_object_origin_uses_legacy_slot(monkeypatch) -> None:
    client = upload_client(monkeypatch, origin=None)
    calls = []

    def gateway(req, *, timeout):
        calls.append(req)
        return json_response({"upload_url": "/api/v1/files"})

    monkeypatch.setattr("image_quality.api._open_request", gateway)
    assert client.request_normalized_asset("run-1", UPLOAD_LEASE, UPLOAD_METADATA) == {"upload_url": "/api/v1/files"}

    req, = calls
    assert_upload_gateway_request(req, LEGACY_SLOT, UPLOAD_LEASE, UPLOAD_METADATA)


@pytest.mark.parametrize(("status", "code", "fallback"), [
    (501, "worker_upload_unavailable", True),
    (404, "route_not_found", True),
    (501, "route_not_found", False),
    (404, "worker_upload_unavailable", False),
    (404, "file_not_found", False),
    (403, "worker_scope_forbidden", False),
    (409, "worker_upload_conflict", False),
    (502, "worker_upload_storage_failed", False),
])
def test_upload_intent_falls_back_only_for_matching_status_and_code(monkeypatch, status, code, fallback) -> None:
    client = upload_client(monkeypatch)
    calls = []
    failure = json_response({"error": {"code": code}})

    def gateway(req, *, timeout):
        calls.append(req)
        if len(calls) == 1:
            raise HTTPError(req.full_url, status, "fixture", failure.headers, failure)
        return json_response({"upload_url": "/api/v1/files"})

    monkeypatch.setattr("image_quality.api._open_request", gateway)
    if fallback:
        assert client.request_normalized_asset("run-1", UPLOAD_LEASE, UPLOAD_METADATA) == {"upload_url": "/api/v1/files"}
    else:
        with pytest.raises(APIError) as rejected:
            client.request_normalized_asset("run-1", UPLOAD_LEASE, UPLOAD_METADATA)
        assert rejected.value.status_code == status

    assert failure.closed
    for req, path in zip(calls, [UPLOAD_INTENT, LEGACY_SLOT] if fallback else [UPLOAD_INTENT], strict=True):
        assert_upload_gateway_request(req, path, UPLOAD_LEASE, UPLOAD_METADATA)


def test_incomplete_upload_intent_cannot_use_legacy_upload(monkeypatch) -> None:
    client = upload_client(monkeypatch)
    calls = []

    def gateway(req, *, timeout):
        calls.append(req)
        return json_response({"file_id": UPLOAD_FILE_ID})

    monkeypatch.setattr("image_quality.api._open_request", gateway)
    with pytest.raises(APIError, match="invalid intent"):
        client.request_normalized_asset("run-1", UPLOAD_LEASE, UPLOAD_METADATA)

    req, = calls
    assert_upload_gateway_request(req, UPLOAD_INTENT, UPLOAD_LEASE, UPLOAD_METADATA)


@pytest.mark.parametrize("object_status", [200, 412, None], ids=["stored", "already-written", "response-lost"])
def test_direct_put_wire_headers_and_same_lease_commit(monkeypatch, object_status) -> None:
    calls = []
    received = {}

    # 服务端先收齐 PUT，再模拟正常响应、条件冲突或响应丢失。三种结果都要由网关复验。
    class ObjectHandler(BaseHTTPRequestHandler):
        def do_PUT(self):
            received.update(
                path=self.path,
                headers={name.lower(): value for name, value in self.headers.items()},
                body=self.rfile.read(int(self.headers["Content-Length"])),
            )
            if object_status is None:
                self.close_connection = True
                return
            self.send_response(object_status)
            self.send_header("Content-Length", "0")
            self.end_headers()

    with ThreadingHTTPServer(("127.0.0.1", 0), ObjectHandler) as server:
        origin = f"http://127.0.0.1:{server.server_port}"

        def gateway(req, *, timeout):
            calls.append(req)
            if req.full_url.endswith(UPLOAD_INTENT):
                return json_response(upload_ticket(origin))
            assert received["body"] == NORMALIZED_PNG
            return json_response({"file": {"id": UPLOAD_FILE_ID, "hash_sha256": NORMALIZED_SHA}})

        monkeypatch.setattr("image_quality.api._open_request", gateway)
        client = upload_client(monkeypatch, origin=origin)
        thread = threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.01}, daemon=True)
        thread.start()
        try:
            slot = client.request_normalized_asset("run-1", UPLOAD_LEASE, UPLOAD_METADATA)
            assert client.upload_normalized(slot, UPLOAD_JOB, UPLOAD_LEASE, NORMALIZED_PNG, NORMALIZED_SHA) == UPLOAD_FILE_ID
        finally:
            server.shutdown()
            thread.join(5)

    assert received["path"] == SIGNED_UPLOAD_PATH
    transport_headers = {"host", "connection", "user-agent", "accept-encoding"}
    assert {name: value for name, value in received["headers"].items() if name not in transport_headers} == UPLOAD_HEADERS
    intent, commit = calls
    assert_upload_gateway_request(intent, UPLOAD_INTENT, UPLOAD_LEASE, UPLOAD_METADATA)
    assert_upload_gateway_request(commit, COMMIT_UPLOAD, UPLOAD_LEASE, {})
    assert intent.get_header("X-request-id") != commit.get_header("X-request-id")


@pytest.mark.parametrize("receipt_sha", [NORMALIZED_SHA, "0" * 64], ids=["matching", "mismatched"])
def test_upload_intent_dedup_receipt_is_reused_only_for_matching_hash(monkeypatch, receipt_sha) -> None:
    client = upload_client(monkeypatch)
    calls = []

    def gateway(req, *, timeout):
        calls.append(req)
        return json_response({"existing_file": {"id": UPLOAD_FILE_ID, "hash_sha256": receipt_sha}})

    monkeypatch.setattr("image_quality.api._open_request", gateway)
    monkeypatch.setattr(client._file_downloads, "_object_open", lambda *args, **kwargs: pytest.fail("receipt reached storage"))
    slot = client.request_normalized_asset("run-1", UPLOAD_LEASE, UPLOAD_METADATA)
    if receipt_sha == NORMALIZED_SHA:
        assert client.upload_normalized(slot, UPLOAD_JOB, UPLOAD_LEASE, NORMALIZED_PNG, NORMALIZED_SHA) == UPLOAD_FILE_ID
    else:
        with pytest.raises(APIError, match="different file hash"):
            client.upload_normalized(slot, UPLOAD_JOB, UPLOAD_LEASE, NORMALIZED_PNG, NORMALIZED_SHA)

    req, = calls
    assert_upload_gateway_request(req, UPLOAD_INTENT, UPLOAD_LEASE, UPLOAD_METADATA)


def test_foreign_upload_origin_stops_without_fallback_or_disclosing_signature(monkeypatch) -> None:
    client = upload_client(monkeypatch)
    calls = []
    foreign_origin = "https://foreign.example"

    def gateway(req, *, timeout):
        calls.append(req)
        return json_response(upload_ticket(foreign_origin))

    monkeypatch.setattr("image_quality.api._open_request", gateway)
    monkeypatch.setattr(client._file_downloads, "_object_open", lambda *args, **kwargs: pytest.fail("foreign origin reached storage"))
    slot = client.request_normalized_asset("run-1", UPLOAD_LEASE, UPLOAD_METADATA)
    with pytest.raises(APIError, match="normalized direct upload was rejected") as rejected:
        client.upload_normalized(slot, UPLOAD_JOB, UPLOAD_LEASE, NORMALIZED_PNG, NORMALIZED_SHA)

    formatted = "".join(traceback.format_exception(rejected.value))
    for value in ("synthetic-upload-signature", foreign_origin, "worker-token", UPLOAD_LEASE.lease_token):
        assert value not in formatted
    req, = calls
    assert_upload_gateway_request(req, UPLOAD_INTENT, UPLOAD_LEASE, UPLOAD_METADATA)


def test_upload_normalized_sends_original_file_with_fixed_content_length(monkeypatch) -> None:
    png = b"\x89PNG\r\n\x1a\n\x00"
    digest = sha256(png).hexdigest()
    uploaded = json.dumps({"file": {"id": "asset-1", "hash_sha256": digest}}).encode()
    received = {}

    # 实际接收连接池发出的 HTTP 数据，验证长度、分片和租约头都经过传输。
    class UploadHandler(BaseHTTPRequestHandler):
        def do_POST(self):
            received["request_line"] = self.requestline
            received["headers"] = self.headers.as_bytes()
            received["body"] = self.rfile.read(int(self.headers["Content-Length"]))
            self.send_response(201)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(uploaded)))
            self.end_headers()
            self.wfile.write(uploaded)

    def send(req, *, timeout):
        assert req.data[1] is png
        return open_gateway_request(req, timeout=timeout)

    monkeypatch.setattr("image_quality.api._open_request", send)
    monkeypatch.setattr("urllib.request.getproxies", dict)
    job = {
        "submission_page_id": "page-1",
        "submission_id": "submission-1",
        "exam_id": "exam-1",
    }
    with ThreadingHTTPServer(("127.0.0.1", 0), UploadHandler) as server:
        thread = threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.01}, daemon=True)
        thread.start()
        try:
            client = EduGradeImageQualityClient(
                f"http://127.0.0.1:{server.server_port}", "demo", "worker", "secret", token="worker-token"
            )
            assert client.upload_normalized({}, job, LEASE, png, digest) == "asset-1"
        finally:
            server.shutdown()
            thread.join(5)

    assert received["request_line"] == "POST /api/v1/files HTTP/1.1"
    body = received["body"]
    form = BytesParser(policy=policy.default).parsebytes(received["headers"] + body)
    assert form["Authorization"] == "Bearer worker-token"
    assert form["X-EduGrade-Worker-Task-ID"] == "task-1"
    assert form["X-EduGrade-Worker-Lease-Token"] == "lease-1"
    assert form["X-EduGrade-Worker-Service"] == "image-quality-worker"
    assert form["X-EduGrade-Worker-Instance-ID"] == "worker-1"
    assert form["Content-Length"] == str(len(body))
    assert form["Transfer-Encoding"] is None
    parts = {part.get_param("name", header="Content-Disposition"): part for part in form.iter_parts()}
    assert {name: part.get_payload() for name, part in parts.items() if name != "file"} == {
        "owner_type": "submission_page_normalized",
        "owner_id": "page-1",
        "submission_id": "submission-1",
        "exam_id": "exam-1",
    }
    assert parts["file"].get_filename() == "normalized-page.png"
    assert parts["file"].get_content_type() == "image/png"
    assert sha256(parts["file"].get_payload(decode=True)).hexdigest() == digest


def test_heartbeat_renews_runtime_and_source_lease(monkeypatch) -> None:
    captured: dict = {}

    class Response:
        def __init__(self):
            self.headers = {"Content-Type": "application/json"}

        def __enter__(self):
            return self

        def __exit__(self, *_args):
            return None

        def read(self, amount=-1) -> bytes:
            return b"{}"[:amount]

    def urlopen(req, timeout):
        captured.update(url=req.full_url, timeout=timeout, payload=json.loads(req.data))
        return Response()

    monkeypatch.setattr("image_quality.api._open_request", urlopen)
    client = EduGradeImageQualityClient(
        "http://api-gateway:8080", "demo", "worker", "secret", token="worker-token"
    )

    client.heartbeat(LEASE, 300, 3)

    assert captured["url"].endswith("/api/v1/internal/worker/tasks/task-1/heartbeat")
    assert captured["timeout"] == 3
    assert captured["payload"] == {
        "lease_token": "lease-1",
        "worker_service": "image-quality-worker",
        "worker_instance_id": "worker-1",
        "state": "running",
        "lease_seconds": 300,
    }


def test_interleaved_lease_contexts_keep_ticket_heartbeat_and_results_scoped(monkeypatch) -> None:
    client = upload_client(monkeypatch)
    requests = []

    def open_gateway(req, *, timeout):
        requests.append(req)
        if req.full_url.endswith("/download-ticket"):
            raise HTTPError(req.full_url, 403, "expired lease", {}, io.BytesIO())
        if req.full_url.endswith(CLAIM_PATH):
            return json_response({"tasks": [activated_task()]}, trace_id="d" * 32)
        if req.full_url.endswith(UPLOAD_INTENT):
            return json_response(upload_ticket(OBJECT_ORIGIN))
        if req.full_url.endswith(COMMIT_UPLOAD):
            return json_response({"file": {"id": UPLOAD_FILE_ID, "hash_sha256": NORMALIZED_SHA}})
        return json_response({})

    def open_object(req, *, timeout):
        assert (req.get_method(), req.full_url) == ("PUT", OBJECT_ORIGIN + SIGNED_UPLOAD_PATH)
        response = io.BytesIO()
        response.status = 200
        return response

    monkeypatch.setattr("image_quality.api._open_request", open_gateway)
    monkeypatch.setattr(client._file_downloads, "_object_open", open_object)
    file_id = "00000000-0000-4000-8000-000000000001"

    # 旧任务下载被拒绝，仍用原租约提交结果。新任务在这次旧回写前申请意图，之后仍用自己的租约提交上传。
    client.heartbeat(LEASE, 300, 3)
    job, = client.claim_jobs("worker-2", 1, 300)
    next_lease = TaskLeaseContext(
        job["runtime_task_id"], job["lease_token"], "image-quality-worker", "worker-2", trace_id=job["trace_id"],
    )
    assert next_lease.trace_id == "d" * 32
    client.heartbeat(next_lease, 300, 3)
    client.heartbeat(LEASE, 300, 3)
    with pytest.raises(APIError) as expired:
        client.download(f"/api/v1/files/{file_id}/download", LEASE)
    assert expired.value.status_code == 403
    slot = client.request_normalized_asset("run-2", next_lease, UPLOAD_METADATA)
    client.submit_result("run-1", LEASE, {"processing_status": "completed"})
    assert client.upload_normalized(slot, job, next_lease, NORMALIZED_PNG, NORMALIZED_SHA) == UPLOAD_FILE_ID
    client.submit_failure("run-2", next_lease, {"processing_status": "retryable_error"})

    runtime = "/api/v1/internal/worker"
    quality = "/api/v1/internal/image-quality"
    requests_by_lease = [
        (f"{runtime}/tasks/task-1/heartbeat", LEASE),
        (CLAIM_PATH, None),
        (f"{runtime}/tasks/task-2/heartbeat", next_lease),
        (f"{runtime}/tasks/task-1/heartbeat", LEASE),
        (f"{runtime}/files/{file_id}/download-ticket", LEASE),
        (UPLOAD_INTENT, next_lease),
        (f"{quality}/runs/run-1/result", LEASE),
        (COMMIT_UPLOAD, next_lease),
        (f"{quality}/runs/run-2/result", next_lease),
    ]
    for req, (path, lease) in zip(requests, requests_by_lease, strict=True):
        assert req.full_url == GATEWAY + path
        assert req.get_method() == "POST"
        headers = {name.lower(): value for name, value in req.header_items()}
        capability = {name: value for name, value in headers.items() if name.startswith("x-edugrade-worker-")}
        expected = {} if lease is None else {name.lower(): value for name, value in lease.capability_headers().items()}
        assert capability == expected
        assert headers["authorization"] == "Bearer worker-token"
        assert headers.get("x-trace-id") == (lease.trace_id if lease is not None else None)
        if lease is not None and req.data is not None:
            assert json.loads(req.data)["lease_token"] == lease.lease_token
    assert len({req.get_header("X-request-id") for req in requests}) == len(requests)

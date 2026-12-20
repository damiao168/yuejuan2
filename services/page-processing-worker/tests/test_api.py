import io
import json
import re
import threading
from concurrent.futures import ThreadPoolExecutor
from unittest.mock import patch
from urllib import error

import pytest
from edugrade_worker_runtime import TaskLeaseContext
from page_processing.api import APIError, AuthenticationError, Client

LEASE = TaskLeaseContext("task-1", "lease-1", "page-processing", "worker-1", trace_id="a" * 32)


def test_upload_page_reuses_authorized_duplicate_asset() -> None:
    existing = {"id": "asset-1", "hash_sha256": "abc123"}
    response = json.dumps({"error": {"code": "duplicate_file"}, "existing_file": existing}).encode()
    conflict = error.HTTPError(
        "http://api/files",
        409,
        "Conflict",
        {"Content-Type": "application/json", "Content-Length": str(len(response))},
        io.BytesIO(response),
    )
    client = Client("http://api", "demo", "worker", "secret", token="token")
    task = {"payload": {"capture_file_id": "capture-1", "exam_id": "exam-1"}}

    with patch("page_processing.api._open_request", side_effect=conflict):
        assert client.upload_page(task, 2, b"png", lease=LEASE) == existing


def test_login_error_preserves_status_and_retry_after() -> None:
    response = io.BytesIO(b'{"error":{"code":"login_rate_limited"}}')
    limited = error.HTTPError(
        "http://api/api/v1/auth/token",
        429,
        "Too Many Requests",
        {"Retry-After": "17"},
        response,
    )
    client = Client("http://api", "demo", "worker", "secret")

    with (
        patch("page_processing.api._open_request", side_effect=limited),
        pytest.raises(APIError, match="api_request_failed:429") as caught,
    ):
        client.login()

    assert caught.value.status_code == 429
    assert caught.value.retry_after == 17.0


def test_login_transport_error_is_exposed_as_retryable_api_error() -> None:
    client = Client("http://api", "demo", "worker", "secret")

    with (
        patch("page_processing.api._open_request", side_effect=error.URLError("connection refused")),
        pytest.raises(APIError, match="api_request_failed:transport") as caught,
    ):
        client.login()

    assert caught.value.status_code is None
    assert caught.value.retry_after is None


def _json_response(payload: dict) -> io.BytesIO:
    response = io.BytesIO(json.dumps(payload).encode())
    response.headers = {"Content-Type": "application/json"}  # type: ignore[attr-defined]
    return response


@pytest.mark.parametrize("method,path,resource_id", [
    ("fail", "/api/v1/internal/capture/files/capture-1/failure", "capture-1"),
    ("fail_registration", "/api/v1/internal/page-registration-runs/run-1/failure", "run-1"),
    ("fail_template_match", "/api/v1/internal/page-template-match-runs/run-2/failure", "run-2"),
])
def test_resource_failure_keeps_the_wire_payload_and_lease(method: str, path: str, resource_id: str) -> None:
    client = Client("http://api", "demo", "worker", "secret", token="worker-token")
    payload = {
        "task_id": LEASE.task_id, "lease_token": LEASE.lease_token, "retryable": False,
        "error_code": "source_not_found", "error_detail": {"stage": "download"}, "duration_ms": 12,
    }
    with patch("page_processing.api._open_request", return_value=_json_response({})) as send:
        getattr(client, method)(resource_id, payload, lease=LEASE)

    req = send.call_args.args[0]
    assert req.get_method() == "POST"
    assert req.full_url == f"http://api{path}"
    assert json.loads(req.data) == payload
    assert req.get_header("Authorization") == "Bearer worker-token"
    assert req.get_header("X-trace-id") == LEASE.trace_id
    assert all(req.get_header(name.capitalize()) == value for name, value in LEASE.capability_headers().items())
    assert req.get_header("Idempotency-key") is None


@pytest.mark.parametrize("operation", ["claim", "heartbeat", "complete", "fail", "download", "download_to_tempfile", "upload"])
@pytest.mark.parametrize("initial_token", ["expired", None])
def test_expired_session_reauthenticates_and_replays_same_task_request(operation: str, initial_token: str | None) -> None:
    client = Client("http://api", "demo", "worker", "secret", token=initial_token)
    task = {"id": "task-1", "lease_token": "lease-1", "payload": {"capture_file_id": "capture-1", "exam_id": "exam-1"}}
    expired = error.HTTPError("http://api", 401, "Unauthorized", {}, io.BytesIO())
    result = {"tasks": [], "file": {"id": "asset-1", "hash_sha256": "abc"}}
    sent = []
    responses = [expired, _json_response({"access_token": "fresh"}), _json_response(result)]

    def send(req, *, timeout):
        # 在首个 401 之前消费整个表单，防止一次性迭代器在重放时丢掉文件。
        body = req.data
        if body is not None and not isinstance(body, bytes):
            body = b"".join(body)
            assert len(body) == int(req.get_header("Content-length"))
        sent.append((
            req.full_url, req.get_header("Authorization"), req.get_header("X-edugrade-worker-lease-token"), body,
            req.get_header("X-request-id"), req.get_header("X-trace-id"), req.get_header("Idempotency-key"),
        ))
        response = responses.pop(0)
        if isinstance(response, Exception):
            raise response
        return response

    with patch("page_processing.api._open_request", side_effect=send):
        if operation == "claim":
            assert client.claim("worker-1", 1, 600) == []
        elif operation == "heartbeat":
            client.heartbeat(LEASE, 600)
        elif operation == "complete":
            client.complete("capture-1", {"task_id": "task-1", "lease_token": "lease-1"}, lease=LEASE)
        elif operation == "fail":
            client.fail_task(LEASE, "invalid_runtime_payload", {"stage": "decode"})
        elif operation == "download":
            assert client.download("/files/asset-1/download", lease=LEASE)
        elif operation == "download_to_tempfile":
            with client.download_to_tempfile("/files/asset-1/download", lease=LEASE) as source:
                assert source.is_file()
            assert not source.exists()
        else:
            assert client.upload_page(task, 1, b"png", lease=LEASE)["id"] == "asset-1"
    assert len(sent) == 3
    assert sent[1][0].endswith("/auth/token") and sent[1][1:3] == (None, None)
    assert sent[0][0] == sent[2][0] and sent[0][3] == sent[2][3]
    expected_lease = None if operation == "claim" else LEASE.lease_token
    assert sent[0][2] == expected_lease
    assert sent[2][1:3] == ("Bearer fresh", expected_lease)
    assert json.loads(sent[1][3])["tenant_code"] == "demo"
    assert len(sent[0][4]) == 32 and sent[0][4] == sent[2][4] != sent[1][4]
    assert sent[1][5] is None
    assert sent[0][5] == sent[2][5] == (None if operation == "claim" else LEASE.trace_id)
    assert sent[1][6] is None
    assert sent[0][6] == sent[2][6]
    if operation == "fail":
        assert sent[0][0] == "http://api/api/v1/internal/worker/tasks/task-1/failure"
        assert json.loads(sent[0][3]) == {
            "lease_token": "lease-1", "retryable": True, "error_code": "invalid_runtime_payload",
            "error_detail": {"stage": "decode"}, "duration_ms": 0,
        }
        assert re.fullmatch(r"worker-failure:[0-9a-f]{64}", sent[0][6])
    else:
        assert sent[0][6] is None


def test_late_replay_401_does_not_discard_a_newer_session() -> None:
    client = Client("http://api", "demo", "worker", "test-only", "expired")
    replay_started, release_replay = threading.Event(), threading.Event()
    tokens = iter(("first-refresh", "second-refresh"))

    def send(req, *, timeout):
        if req.full_url.endswith("/auth/token"):
            return _json_response({"access_token": next(tokens)})
        bearer = req.get_header("Authorization")
        if bearer == "Bearer second-refresh":
            return _json_response({})
        if bearer == "Bearer first-refresh" and "/task-1/" in req.full_url:
            # 第二个任务先换出新令牌。第一个任务随后才收到旧重放的错误。
            replay_started.set()
            assert release_replay.wait(5)
        raise error.HTTPError(req.full_url, 401, "Unauthorized", {}, io.BytesIO())

    newer_lease = TaskLeaseContext("task-2", "lease-2", "page-processing", "worker-1")
    with patch("page_processing.api._open_request", side_effect=send), ThreadPoolExecutor(max_workers=1) as pool:
        first = pool.submit(client.heartbeat, LEASE, 60)
        try:
            assert replay_started.wait(5)
            client.heartbeat(newer_lease, 60)
        finally:
            release_replay.set()
        with pytest.raises(AuthenticationError, match="session_refresh_rejected"):
            first.result(timeout=5)
    assert client.token == "second-refresh"


def test_second_unauthorized_response_does_not_loop_login() -> None:
    client = Client("http://api", "demo", "worker", "secret", token="expired")
    unauthorized = lambda: error.HTTPError("http://api", 401, "Unauthorized", {}, io.BytesIO())
    with (
        patch("page_processing.api._open_request", side_effect=[unauthorized(), _json_response({"access_token": "fresh"}), unauthorized()]) as send,
        pytest.raises(AuthenticationError, match="session_refresh_rejected"),
    ):
        client.claim("worker-1", 1, 600)
    assert send.call_count == 3 and client.token is None


def test_concurrent_expired_heartbeats_share_refresh_and_keep_each_lease() -> None:
    client = Client("http://api", "demo", "worker", "secret", token="expired")
    expired_requests = threading.Barrier(2)
    other_lease = TaskLeaseContext("task-2", "lease-2", "page-processing", "worker-2")
    leases = {lease.task_id: lease for lease in (LEASE, other_lease)}
    logins: list[str] = []
    retries: list[str] = []

    def send(req, *, timeout):
        token = req.get_header("Authorization")
        headers = {key.lower(): value for key, value in req.header_items()}
        if req.full_url.endswith("/auth/token"):
            assert token is None and not any(key.startswith("x-edugrade-worker-") for key in headers)
            logins.append(req.full_url)
            return _json_response({"access_token": "fresh"})
        task_id = req.full_url.split("/")[-2]
        lease = leases[task_id]
        assert all(headers[key.lower()] == value for key, value in lease.capability_headers().items())
        assert json.loads(req.data) == {
            "lease_token": lease.lease_token, "worker_service": lease.worker_service,
            "worker_instance_id": lease.worker_id, "state": "running",
            "progress": {"stage": task_id}, "lease_seconds": 600,
        }
        if token == "Bearer expired":
            expired_requests.wait(timeout=5)
            raise error.HTTPError(req.full_url, 401, "Unauthorized", {}, io.BytesIO())
        assert token == "Bearer fresh"
        retries.append(task_id)
        return _json_response({})

    # 两份租约的心跳同时收到 401。会话刷新只执行一次，两次重放各自保留原任务身份及进度。
    with patch("page_processing.api._open_request", side_effect=send), ThreadPoolExecutor(max_workers=2) as pool:
        futures = [
            pool.submit(client.heartbeat, lease, 600, progress={"stage": lease.task_id})
            for lease in leases.values()
        ]
        for future in futures:
            future.result(timeout=6)
    assert sorted(retries) == sorted(leases)
    assert len(logins) == 1


@pytest.mark.parametrize("streamed", [False, True])
def test_download_rejects_cross_origin_url_before_sending_worker_token(streamed: bool) -> None:
    client = Client("http://api", "demo", "worker", "secret", token="worker-token")

    with pytest.raises(APIError, match="configured API origin"):
        if streamed:
            with client.download_to_tempfile("https://attacker.invalid/collect", lease=LEASE):
                pytest.fail("cross-origin download succeeded")
        else:
            client.download("https://attacker.invalid/collect", lease=LEASE)


def test_download_preserves_forbidden_status_as_stable_error() -> None:
    forbidden = error.HTTPError("http://api/files/file-1/download", 403, "Forbidden", {}, io.BytesIO())
    client = Client("http://api", "demo", "worker", "secret", token="worker-token")

    with (
        patch("page_processing.api._open_request", side_effect=forbidden),
        pytest.raises(APIError, match="source_download_forbidden") as caught,
    ):
        client.download("/files/file-1/download", lease=LEASE)

    assert caught.value.status_code == 403

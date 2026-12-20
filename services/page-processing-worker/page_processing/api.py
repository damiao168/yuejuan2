from __future__ import annotations

import hashlib
import json
import math
from collections.abc import Iterator
from contextlib import contextmanager
from dataclasses import dataclass, field
from datetime import UTC, datetime
from email.utils import parsedate_to_datetime
from pathlib import Path
from tempfile import TemporaryDirectory
from typing import Any
from urllib import error, request
from urllib.parse import quote
from uuid import UUID

from edugrade_worker_runtime import (
    MAX_DOCUMENT_RESPONSE_BYTES,
    ResponseValidationError,
    TaskLeaseContext,
    copy_file_response,
    read_file_response,
    read_json_response,
)
from edugrade_worker_runtime.download_tickets import (
    WorkerFileDownloads,
    ticket_feature_unavailable,
)
from edugrade_worker_runtime.gateway import (
    EduGradeWorkerClient,
    GatewayRequestError,
    SessionRefreshError,
    trusted_gateway_url,
)
from edugrade_worker_runtime.gateway import (
    open_gateway_request as _open_request,
)
from edugrade_worker_runtime.http import FileExpectation
from edugrade_worker_runtime.multipart import set_multipart_file
from edugrade_worker_runtime.tracing import (
    include_claim_trace,
    internal_request_headers,
)

WORKER_SERVICE = "page-processing"


class APIError(GatewayRequestError):
    pass


class AuthenticationError(APIError):
    """会话刷新仍失败；主循环等待后重试，不能把它当成页面解码失败。"""


class _WorkerUploadUnavailable(APIError):
    """旧部署没有此项产物直传能力。"""


@dataclass
class Client(EduGradeWorkerClient):
    _file_downloads: WorkerFileDownloads = field(default_factory=WorkerFileDownloads, init=False, repr=False)

    def login(self, *, timeout: float | None = None) -> None:
        payload = self._json("POST", "/api/v1/auth/token", {"tenant_code": self.tenant_code, "username": self.username, "password": self.password, "client_type": "service", "device_name": "Page Processing Worker"}, auth=False, timeout=timeout)
        token = payload.get("access_token")
        if not isinstance(token, str) or not token:
            raise APIError("login_missing_access_token")
        self.token = token

    def claim(self, worker_id: str, limit: int, lease_seconds: int) -> list[dict[str, Any]]:
        payload = self._json(
            "POST", "/api/v1/internal/worker/tasks/claim",
            {"queue_name": WORKER_SERVICE, "worker_service": WORKER_SERVICE, "worker_instance_id": worker_id, "limit": limit, "lease_seconds": lease_seconds},
            claim_key="tasks",
        )
        tasks = payload.get("tasks", [])
        return tasks if isinstance(tasks, list) else []

    def heartbeat(self, lease: TaskLeaseContext, lease_seconds: int, timeout: float | None = None, progress: dict[str, Any] | None = None) -> None:
        self._json("POST", f"/api/v1/internal/worker/tasks/{lease.task_id}/heartbeat", {
            "lease_token": lease.lease_token,
            "worker_service": lease.worker_service,
            "worker_instance_id": lease.worker_id,
            "state": "running",
            "progress": progress or {},
            "lease_seconds": lease_seconds,
        }, timeout=timeout, lease=lease)

    def download(self, path: str, *, lease: TaskLeaseContext | None) -> bytes:
        """没有任务租约的调用显式传 None，此时沿用网关代理。"""
        with self._download_response(path, lease=lease) as (response, expected):
            return read_file_response(response, MAX_DOCUMENT_RESPONSE_BYTES, expected=expected)

    @contextmanager
    def download_to_tempfile(self, path: str, *, lease: TaskLeaseContext) -> Iterator[Path]:
        """仅向解码器交付校验通过的文件，离开上下文时删除原件及失败的部分下载。"""
        with TemporaryDirectory(prefix="edugrade-page-input-") as directory:
            target = Path(directory) / "source"
            with self._download_response(path, lease=lease) as (response, expected), target.open("wb") as output:
                copy_file_response(response, output, MAX_DOCUMENT_RESPONSE_BYTES, expected=expected)
            # 写入句柄先关闭，PDFium 和 Pillow 可在 Windows 上从路径重新打开文件。
            yield target

    @contextmanager
    def _download_response(self, path: str, *, lease: TaskLeaseContext | None) -> Iterator[tuple[Any, FileExpectation | None]]:
        req = self._request("GET", path, None, lease=lease)
        try:
            with self._file_downloads.open(req, self._open, MAX_DOCUMENT_RESPONSE_BYTES, timeout=120) as transfer:
                yield transfer
        except error.HTTPError as exc:
            if exc.code in {401, 403}:
                code = "source_download_forbidden"
            elif exc.code == 404:
                code = "source_not_found"
            else:
                code = "source_download_failed"
            retry_after = _retry_after_seconds(exc.headers)
            exc.close()
            raise APIError(code, status_code=exc.code, retry_after=retry_after) from exc
        except (OSError, ResponseValidationError) as exc:
            raise APIError("source_download_failed") from exc

    def upload_page(self, task: dict[str, Any], page_index: int, png: bytes, *, lease: TaskLeaseContext) -> dict[str, Any]:
        payload = task.get("payload") or {}
        return self.upload_asset(task, "capture_page_decoded", str(payload["capture_file_id"]), f"page-{page_index:04d}.png", png, lease=lease)

    @property
    def direct_output_configured(self) -> bool:
        return self._file_downloads.direct_storage_configured

    def upload_capture_pdf_page(
        self, capture_file_id: str, page_index: int, png: bytes, *, width: int, height: int,
        lease: TaskLeaseContext, allow_legacy: bool,
    ) -> tuple[str, str] | None:
        """返回已确认的意图 ID 和摘要。只有首个签发明确报告不支持时可以返回 None。"""
        path = f"/api/v1/internal/capture/files/{quote(capture_file_id, safe='')}/upload-intents"
        return self._upload_worker_output(path, png, {"source_index": page_index, "pixel_width": width, "pixel_height": height},
                                          lease=lease, error_prefix="capture_decode", allow_legacy=allow_legacy)

    def upload_registration_output(
        self, run_id: str, slot_kind: str, slot_key: str, png: bytes, *, lease: TaskLeaseContext, allow_legacy: bool = False,
    ) -> tuple[str, str] | None:
        """配准产物按任务冻结的页、题或组标识登记，序号文件名不参与授权。"""
        path = f"/api/v1/internal/page-registration-runs/{quote(run_id, safe='')}/upload-intents"
        return self._upload_worker_output(path, png, {"slot_kind": slot_kind, "slot_key": slot_key},
                                          lease=lease, error_prefix="registration",
                                          allow_legacy=allow_legacy and slot_kind == "registered_page" and slot_key == "page")

    def _upload_worker_output(
        self, path: str, png: bytes, slot: dict[str, Any], *, lease: TaskLeaseContext, error_prefix: str, allow_legacy: bool,
    ) -> tuple[str, str] | None:
        digest = hashlib.sha256(png).hexdigest()
        invalid_receipt = f"{error_prefix}_upload_invalid_response"
        fallback_errors = {501: f"{error_prefix}_upload_unavailable", 404: "route_not_found"} if allow_legacy else None
        try:
            intent = self._json("POST", path, {
                "lease_token": lease.lease_token, "content_type": "image/png", "byte_size": len(png), "sha256": digest, **slot,
            }, lease=lease, expected_status=201, invalid_response_code=invalid_receipt, fallback_errors=fallback_errors)
        except _WorkerUploadUnavailable:
            return None
        intent_id = _worker_upload_id(intent, digest, invalid_receipt)
        if intent["verified"]:
            return intent_id, digest
        if intent.get("upload_method") != "PUT":
            raise APIError(invalid_receipt)
        try:
            self._file_downloads.put_worker_output(intent, png, "image/png", digest, timeout=120)
        except ResponseValidationError:
            raise APIError(f"{error_prefix}_object_upload_rejected") from None
        except ConnectionError:
            # PUT 响应丢失时对象可能已存在。让网关核验原意图，不能换成代理上传。
            pass

        commit_path = f"{path}/{intent_id}/commit"
        confirmed = self._json("POST", commit_path, {"lease_token": lease.lease_token}, lease=lease,
                               expected_status=200, invalid_response_code=invalid_receipt, replay_on_disconnect=True)
        if _worker_upload_id(confirmed, digest, invalid_receipt) != intent_id or not confirmed["verified"]:
            raise APIError(invalid_receipt)
        return intent_id, digest

    def upload_asset(self, task: dict[str, Any], owner_type: str, owner_id: str, filename: str, png: bytes, *, lease: TaskLeaseContext) -> dict[str, Any]:
        payload = task.get("payload") or {}
        fields = {
            "owner_type": owner_type,
            "owner_id": owner_id,
            "exam_id": str(payload["exam_id"]),
        }
        req = self._request("POST", "/api/v1/files", None, lease=lease)
        set_multipart_file(req, fields, filename, "image/png", png)
        try:
            with self._open(req, timeout=180) as response:
                result = json.loads(read_json_response(response).decode("utf-8"))
        except error.HTTPError as exc:
            with exc:
                if exc.code == 409:
                    existing = _existing_asset_from_conflict(exc)
                    if existing is not None:
                        return existing
            raise APIError(f"decoded_page_upload_failed:{exc.code}", status_code=exc.code) from exc
        except ResponseValidationError as exc:
            raise APIError("decoded_page_upload_invalid_response") from exc
        file_info = result.get("file") or {}
        if not file_info.get("id") or not file_info.get("hash_sha256"):
            raise APIError("decoded_page_upload_invalid_response")
        return file_info

    def complete(self, capture_file_id: str, payload: dict[str, Any], *, lease: TaskLeaseContext) -> None:
        self._json("POST", f"/api/v1/internal/capture/files/{capture_file_id}/result", payload,
                   lease=lease, replay_on_disconnect=True)

    def fail(self, capture_file_id: str, payload: dict[str, Any], *, lease: TaskLeaseContext) -> None:
        self._json("POST", f"/api/v1/internal/capture/files/{capture_file_id}/failure", payload, lease=lease)

    def complete_registration(self, run_id: str, payload: dict[str, Any], *, lease: TaskLeaseContext) -> None:
        self._json("POST", f"/api/v1/internal/page-registration-runs/{run_id}/result", payload,
                   lease=lease, replay_on_disconnect="registered_upload_intent_id" in payload)

    def fail_registration(self, run_id: str, payload: dict[str, Any], *, lease: TaskLeaseContext) -> None:
        self._json("POST", f"/api/v1/internal/page-registration-runs/{run_id}/failure", payload, lease=lease)

    def complete_template_match(self, run_id: str, payload: dict[str, Any], *, lease: TaskLeaseContext) -> None:
        self._json("POST", f"/api/v1/internal/page-template-match-runs/{run_id}/result", payload, lease=lease)

    def fail_template_match(self, run_id: str, payload: dict[str, Any], *, lease: TaskLeaseContext) -> None:
        self._json("POST", f"/api/v1/internal/page-template-match-runs/{run_id}/failure", payload, lease=lease)

    def complete_correction(self, correction_id: str, payload: dict[str, Any], *, lease: TaskLeaseContext) -> None:
        self._json("POST", f"/api/v1/internal/page-registration-corrections/{correction_id}/result", payload, lease=lease)

    def fail_correction(self, correction_id: str, payload: dict[str, Any], *, lease: TaskLeaseContext) -> None:
        self._json("POST", f"/api/v1/internal/page-registration-corrections/{correction_id}/failure", payload, lease=lease)

    def complete_omr(self, run_id: str, payload: dict[str, Any], *, lease: TaskLeaseContext) -> None:
        self._json("POST", f"/api/v1/internal/omr-runs/{run_id}/result", payload, lease=lease)

    def fail_omr(self, run_id: str, payload: dict[str, Any], *, lease: TaskLeaseContext) -> None:
        self._json("POST", f"/api/v1/internal/omr-runs/{run_id}/failure", payload, lease=lease)

    def fail_task(self, lease: TaskLeaseContext, error_code: str, detail: dict[str, Any]) -> None:
        self._json("POST", f"/api/v1/internal/worker/tasks/{lease.task_id}/failure", {
            "lease_token": lease.lease_token,
            "retryable": True,
            "error_code": error_code,
            "error_detail": detail,
            "duration_ms": 0,
        }, lease=lease, idempotency_key=lease.failure_idempotency_key())

    def complete_paper_import_decode(self, import_id: str, payload: dict[str, Any], *, lease: TaskLeaseContext) -> None:
        self._json("POST", f"/api/v1/internal/paper-imports/{import_id}/decode-result", payload, lease=lease)

    def fail_paper_import(self, import_id: str, lease: TaskLeaseContext, error_code: str, detail: dict[str, Any], retryable: bool) -> None:
        self._json("POST", f"/api/v1/internal/paper-imports/{import_id}/failure", {"task_id": lease.task_id, "lease_token": lease.lease_token, "retryable": retryable, "error_code": error_code, "error_detail": detail, "duration_ms": 0}, lease=lease)

    def _json(
        self, method: str, path: str, payload: dict[str, Any], auth: bool = True, timeout: float | None = None, *,
        lease: TaskLeaseContext | None = None, claim_key: str | None = None, idempotency_key: str | None = None,
        expected_status: int | None = None, invalid_response_code: str = "api_invalid_response", fallback_errors: dict[int, str] | None = None,
        replay_on_disconnect: bool = False,
    ) -> dict[str, Any]:
        req = self._request(method, path, json.dumps(payload).encode("utf-8"), auth=auth, lease=lease)
        req.add_header("Content-Type", "application/json")
        if idempotency_key is not None:
            req.add_header("Idempotency-Key", idempotency_key)
        for attempt in range(2 if replay_on_disconnect else 1):
            try:
                with self._open(req, timeout=120 if timeout is None else timeout, auth=auth) as response:
                    if expected_status is not None and response.status != expected_status:
                        raise APIError(invalid_response_code, status_code=response.status)
                    raw = read_json_response(response)
            except error.HTTPError as exc:
                if fallback_errors is not None and ticket_feature_unavailable(exc, fallback_errors):
                    raise _WorkerUploadUnavailable(fallback_errors[exc.code], status_code=exc.code) from None
                exc.close()
                raise APIError(
                    f"api_request_failed:{exc.code}",
                    status_code=exc.code,
                    retry_after=_retry_after_seconds(exc.headers),
                ) from exc
            except OSError as exc:
                # 只有确认和结果提交有相同回执可重放。重发时保留正文和原租约。
                if replay_on_disconnect and attempt == 0:
                    continue
                raise APIError("api_request_failed:transport") from exc
            except ResponseValidationError as exc:
                raise APIError("api_request_failed:transport") from exc
            break
        try:
            return include_claim_trace(json.loads(raw.decode("utf-8")), claim_key, response.headers) if raw else {}
        except (UnicodeDecodeError, json.JSONDecodeError):
            if expected_status is not None:
                raise APIError(invalid_response_code) from None
            raise

    def _open(self, req: request.Request, *, timeout: float, auth: bool = True) -> Any:
        try:
            return self.open_with_session(req, timeout=timeout, authenticate=auth, send=_open_request)
        except SessionRefreshError as exc:
            raise AuthenticationError(str(exc), status_code=exc.status_code, retry_after=exc.retry_after) from exc

    def _request(self, method: str, path: str, body: bytes | None, auth: bool = True, *, lease: TaskLeaseContext | None = None) -> request.Request:
        try:
            url = trusted_gateway_url(self.base_url, path)
        except GatewayRequestError as exc:
            raise APIError(str(exc)) from exc
        headers = {"Accept": "application/json", **internal_request_headers(lease.trace_id if auth and lease else None)}
        if auth:
            # 捕获构建请求时的会话，避免并发刷新令牌时读到两个不同的值。
            token = self.token
            if token:
                headers["Authorization"] = "Bearer " + token
            # 请求创建时固定租约能力，401 重放只替换会话令牌。
            if lease is not None:
                headers.update(lease.capability_headers())
        return request.Request(url, data=body, headers=headers, method=method)


def _worker_upload_id(payload: Any, digest: str, invalid_response_code: str) -> str:
    if (not isinstance(payload, dict) or payload.get("expected_sha256") != digest
            or not isinstance(payload.get("verified"), bool)):
        raise APIError(invalid_response_code)
    value = payload.get("intent_id")
    try:
        if not isinstance(value, str) or str(UUID(value)) != value:
            raise ValueError
    except ValueError:
        raise APIError(invalid_response_code) from None
    return value


def _existing_asset_from_conflict(response: error.HTTPError) -> dict[str, Any] | None:
    try:
        duplicate = json.loads(read_json_response(response).decode("utf-8"))
        existing = duplicate.get("existing_file") or {}
    except (ResponseValidationError, UnicodeDecodeError, json.JSONDecodeError):
        return None
    # 409 只有同时携带资产 ID 和 hash 才能复用；解析失败或字段不完整仍按原上传失败处理。
    if existing.get("id") and existing.get("hash_sha256"):
        return existing
    return None


def _retry_after_seconds(headers: Any) -> float | None:
    """Parse Retry-After as either delta seconds or an HTTP date."""
    if headers is None:
        return None
    raw = headers.get("Retry-After")
    if raw is None:
        return None
    value = str(raw).strip()
    if not value:
        return None
    try:
        seconds = float(value)
    except ValueError:
        seconds = math.nan
    if math.isfinite(seconds) and seconds >= 0:
        return seconds
    try:
        retry_at = parsedate_to_datetime(value)
    except (TypeError, ValueError, OverflowError):
        return None
    if retry_at.tzinfo is None:
        retry_at = retry_at.replace(tzinfo=UTC)
    return max(0.0, (retry_at - datetime.now(UTC)).total_seconds())

from __future__ import annotations

import json
import logging
from dataclasses import dataclass, field
from typing import Any
from urllib import error, request
from urllib.parse import quote
from uuid import UUID

from edugrade_worker_runtime import (
    MAX_IMAGE_RESPONSE_BYTES,
    ResponseValidationError,
    TaskLeaseContext,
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
from edugrade_worker_runtime.multipart import set_multipart_file
from edugrade_worker_runtime.tracing import (
    include_claim_trace,
    internal_request_headers,
)

WORKER_SERVICE = "image-quality-worker"
_QUEUE_NAME = "image-quality"
LOGGER = logging.getLogger(__name__)


class APIError(GatewayRequestError):
    pass


class AuthenticationError(APIError):
    pass


class _DirectUploadUnavailable(APIError):
    pass


def _canonical_uuid(value: Any) -> str:
    try:
        if isinstance(value, str) and str(UUID(value)) == value:
            return value
    except ValueError:
        pass
    raise APIError("normalized direct upload returned an invalid file id")


def _direct_file_id(file: Any, sha256: str) -> str:
    if not isinstance(file, dict) or file.get("hash_sha256") != sha256:
        raise APIError("normalized direct upload returned a different file hash")
    return _canonical_uuid(file.get("id"))


@dataclass
class EduGradeImageQualityClient(EduGradeWorkerClient):
    _file_downloads: WorkerFileDownloads = field(default_factory=WorkerFileDownloads, init=False, repr=False)

    def login(self, *, timeout: float | None = None) -> None:
        response = self._request(
            "POST",
            "/api/v1/auth/token",
            {"tenant_code": self.tenant_code, "username": self.username, "password": self.password, "client_type": "service", "device_name": "Image Quality Worker"},
            require_auth=False,
            timeout=60 if timeout is None else timeout,
        )
        token = response.get("access_token")
        if not isinstance(token, str) or not token:
            raise AuthenticationError("login response did not include access_token")
        self.token = token

    def claim_jobs(self, worker_instance_id: str, limit: int, lease_seconds: int) -> list[dict[str, Any]]:
        worker_instance_id = worker_instance_id.strip()
        response = self._request(
            "POST",
            "/api/v1/internal/worker/tasks/claim",
            {
                "queue_name": _QUEUE_NAME,
                "worker_service": WORKER_SERVICE,
                "worker_instance_id": worker_instance_id,
                "limit": limit,
                "lease_seconds": lease_seconds,
            },
            claim_key="tasks",
        )
        tasks = response.get("tasks") if isinstance(response, dict) else None
        if not isinstance(tasks, list):
            raise APIError("image quality claim response is missing the task list")
        jobs = []
        invalid_job = None
        for task in tasks:
            try:
                jobs.append(_activated_job(task, worker_instance_id))
            except APIError as exc:
                invalid_job = exc
        if invalid_job is not None:
            if not jobs:
                raise invalid_job
            # 损坏的租约由网关回收；同批其他已激活的任务仍应执行和结算。
            LOGGER.warning("image quality claim includes invalid jobs", extra={"error_type": type(invalid_job).__name__})
        return jobs

    def heartbeat(self, lease: TaskLeaseContext, lease_seconds: int, timeout: float) -> None:
        self._request(
            "POST",
            f"/api/v1/internal/worker/tasks/{lease.task_id}/heartbeat",
            {
                "lease_token": lease.lease_token,
                "worker_service": lease.worker_service,
                "worker_instance_id": lease.worker_id,
                "state": "running",
                "lease_seconds": lease_seconds,
            },
            lease=lease,
            timeout=timeout,
        )

    def download(self, url: str, lease: TaskLeaseContext) -> bytes:
        # 票据请求沿用下载请求的租约头，用原认领的身份取得该任务的文件。
        req = self._build_request("GET", url, None, lease=lease)
        try:
            with self._file_downloads.open(req, self._open, MAX_IMAGE_RESPONSE_BYTES, timeout=60) as (response, expected):
                return read_file_response(response, MAX_IMAGE_RESPONSE_BYTES, expected=expected)
        except error.HTTPError as exc:
            exc.close()
            if exc.code == 401:
                raise AuthenticationError(f"download unauthorized: {exc.code}") from exc
            raise APIError(f"download failed: {exc.code}", status_code=exc.code) from exc
        except (OSError, ResponseValidationError) as exc:
            raise APIError("download failed") from exc

    def request_normalized_asset(self, run_id: str, lease: TaskLeaseContext, payload: dict[str, Any]) -> dict[str, Any]:
        data = {**payload, "lease_token": lease.lease_token}
        if self._file_downloads.direct_storage_configured:
            try:
                slot = self._request(
                    "POST", "/api/v1/internal/worker/files/upload-intent",
                    data, lease=lease, allow_legacy_upload=True,
                )
            except _DirectUploadUnavailable:
                pass
            else:
                if not isinstance(slot, dict) or (slot.get("upload_method") != "PUT" and "existing_file" not in slot):
                    raise APIError("normalized direct upload returned an invalid intent")
                return slot
        return self._request(
            "POST", f"/api/v1/internal/image-quality/runs/{quote(run_id, safe='')}/normalized-assets",
            data, lease=lease,
        )

    def upload_normalized(
        self, slot: dict[str, Any], job: dict[str, Any], lease: TaskLeaseContext, normalized_png: bytes, sha256: str,
    ) -> str:
        if "existing_file" in slot:
            return _direct_file_id(slot["existing_file"], sha256)
        if slot.get("upload_method") == "PUT":
            return self._upload_normalized_direct(slot, lease, normalized_png, sha256)
        upload_url = str(slot.get("upload_url") or "/api/v1/files")
        fields = {
            "owner_type": "submission_page_normalized",
            "owner_id": str(job["submission_page_id"]),
            "submission_id": str(job["submission_id"]),
            "exam_id": str(job["exam_id"]),
        }
        req = self._build_request("POST", upload_url, None, lease=lease)
        set_multipart_file(req, fields, "normalized-page.png", "image/png", normalized_png)
        try:
            with self._open(req, timeout=120) as response:
                raw = read_json_response(response)
        except error.HTTPError as exc:
            # 重跑会生成同一张标准化图片；服务端已授权的同页、同答卷、同哈希资源可复用。
            # 不能把其他 409 或仅凭文件名相同的资源当作成功，否则可能关联到别人的页面。
            if exc.code != 409:
                exc.close()
                raise APIError(f"normalized upload failed: {exc.code}") from exc
            try:
                with exc:
                    duplicate = json.loads(read_json_response(exc).decode("utf-8"))
                existing = duplicate.get("existing_file") or {}
                if (duplicate.get("error", {}).get("code") != "duplicate_file"
                        or existing.get("owner_type") != "submission_page_normalized"
                        or existing.get("owner_id") != str(job["submission_page_id"])
                        or existing.get("submission_id") != str(job["submission_id"])
                        or existing.get("hash_sha256") not in (sha256, "sha256:" + sha256)):
                    raise APIError("normalized upload duplicate does not match this page")
                raw = json.dumps({"file": existing}).encode("utf-8")
            except (ResponseValidationError, ValueError, TypeError, AttributeError) as invalid:
                raise APIError("normalized upload returned an invalid duplicate response") from invalid
        except ResponseValidationError as exc:
            raise APIError("normalized upload returned an invalid response") from exc
        payload = json.loads(raw.decode("utf-8"))
        file_info = payload.get("file") or {}
        if file_info.get("hash_sha256") not in (sha256, "sha256:" + sha256):
            raise APIError("normalized upload hash mismatch")
        file_id = file_info.get("id")
        if not isinstance(file_id, str) or not file_id:
            raise APIError("normalized upload response missing file id")
        return file_id

    def _upload_normalized_direct(
        self, slot: dict[str, Any], lease: TaskLeaseContext, content: bytes, sha256: str,
    ) -> str:
        intent_id = _canonical_uuid(slot.get("file_id"))
        try:
            self._file_downloads.put_worker_output(slot, content, "image/png", sha256, timeout=120)
        except ResponseValidationError:
            raise APIError("normalized direct upload was rejected") from None
        except ConnectionError:
            # 连接断开时写入结果不明。只向原任务提交核验，不切换到旧上传路径。
            pass
        response = self._request(
            "POST", f"/api/v1/internal/worker/files/{intent_id}/commit",
            {"lease_token": lease.lease_token}, lease=lease,
        )
        return _direct_file_id(response.get("file"), sha256)

    def submit_result(self, run_id: str, lease: TaskLeaseContext, payload: dict[str, Any]) -> None:
        self._request(
            "POST", f"/api/v1/internal/image-quality/runs/{run_id}/result",
            {**payload, "lease_token": lease.lease_token}, lease=lease,
        )

    def submit_failure(self, run_id: str, lease: TaskLeaseContext, payload: dict[str, Any]) -> None:
        self.submit_result(run_id, lease, payload)

    def _request(
        self, method: str, path: str, payload: dict[str, Any] | None = None, *,
        require_auth: bool = True, lease: TaskLeaseContext | None = None, timeout: float = 60,
        claim_key: str | None = None, allow_legacy_upload: bool = False,
    ) -> dict[str, Any]:
        req = self._build_request(method, path, payload if method != "GET" else None, require_auth=require_auth, lease=lease)
        try:
            with self._open(req, timeout=timeout, authenticate=require_auth) as response:
                raw = read_json_response(response)
        except error.HTTPError as exc:
            if allow_legacy_upload and ticket_feature_unavailable(exc, {501: "worker_upload_unavailable", 404: "route_not_found"}):
                raise _DirectUploadUnavailable("worker direct upload is unavailable", status_code=exc.code) from None
            exc.close()
            if exc.code == 401:
                raise AuthenticationError(f"unauthorized: {exc.code}") from exc
            raise APIError(f"api request failed: {exc.code}", status_code=exc.code) from exc
        except (OSError, ResponseValidationError) as exc:
            raise APIError("api request failed") from exc
        if not raw:
            return {}
        return include_claim_trace(json.loads(raw.decode("utf-8")), claim_key, response.headers)

    def _open(self, req: request.Request, *, timeout: float, authenticate: bool = True) -> Any:
        try:
            return self.open_with_session(req, timeout=timeout, authenticate=authenticate, send=_open_request)
        except SessionRefreshError as exc:
            raise AuthenticationError(str(exc), status_code=exc.status_code, retry_after=exc.retry_after) from exc

    def _build_request(
        self, method: str, path_or_url: str, payload: dict[str, Any] | None, *,
        require_auth: bool = True, lease: TaskLeaseContext | None = None,
    ) -> request.Request:
        # 下载和上传地址可能来自任务响应；发送服务令牌前必须验证仍为配置的 API 同源。
        try:
            url = trusted_gateway_url(self.base_url, path_or_url)
        except GatewayRequestError as exc:
            raise APIError(str(exc)) from exc
        body = None if payload is None else json.dumps(payload).encode("utf-8")
        headers = {"Accept": "application/json", **internal_request_headers(lease.trace_id if require_auth and lease else None)}
        if payload is not None:
            headers["Content-Type"] = "application/json"
        if require_auth:
            # 捕获构建请求时的会话，刷新只影响后续请求或该请求的重放。
            token = self.token
            if token:
                headers["Authorization"] = f"Bearer {token}"
            if lease is not None:
                headers.update(lease.capability_headers())
        return request.Request(url, data=body, headers=headers, method=method)


def _activated_job(task: Any, worker_instance_id: str) -> dict[str, Any]:
    # 旧网关可能已签发通用租约，却未激活画质运行。遇到这种响应时让租约到期，由网关恢复。
    # 不能在同一次认领中重发请求或改调旧入口，否则可能同时领取第二个任务。
    if (
        not isinstance(task, dict)
        or task.get("status") != "running"
        or task.get("queue_name") != _QUEUE_NAME
        or task.get("task_type") != "image_quality"
        or task.get("source_type") != "image_quality_run"
        or task.get("worker_service") != WORKER_SERVICE
        or task.get("worker_instance_id") != worker_instance_id
    ):
        raise APIError("image quality claim did not activate the source run")

    payload = task.get("payload")
    if not isinstance(payload, dict) or payload.get("run_id") != task.get("source_id"):
        raise APIError("image quality claim has invalid source metadata")

    job = {
        "runtime_task_id": task.get("id"),
        "lease_token": task.get("lease_token"),
        "lease_expires_at": task.get("lease_expires_at"),
        "run_id": payload.get("run_id"),
        "exam_id": payload.get("exam_id"),
        "submission_id": payload.get("submission_id"),
        "submission_page_id": payload.get("submission_page_id"),
        "source_file_asset_id": payload.get("source_file_asset_id"),
        "source_sha256": payload.get("source_sha256"),
        "download_url": payload.get("download_url"),
    }
    attempt_no = task.get("attempt_count")
    page_no = payload.get("page_no")
    if (
        any(not isinstance(value, str) or not value.strip() for value in job.values())
        or type(attempt_no) is not int or attempt_no < 1
        or type(page_no) is not int or page_no < 1
    ):
        raise APIError("image quality claim has invalid source metadata")

    return {
        **job,
        "attempt_no": attempt_no,
        "page_no": page_no,
        "profile": {
            "name": payload.get("profile_name"),
            "version": payload.get("profile_version"),
            "config_hash": payload.get("profile_config_hash"),
            "metric_schema_version": payload.get("metric_schema_version"),
            "report_schema_version": payload.get("report_schema_version"),
        },
        **({"trace_id": task["trace_id"]} if "trace_id" in task else {}),
    }

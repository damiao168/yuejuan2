from __future__ import annotations

import base64
import json
from dataclasses import dataclass, field
from typing import Any
from urllib import error, request

from edugrade_worker_runtime import (
    MAX_DOCUMENT_RESPONSE_BYTES,
    ResponseValidationError,
    TaskLeaseContext,
    read_file_response,
    read_json_response,
)
from edugrade_worker_runtime.download_tickets import WorkerFileDownloads
from edugrade_worker_runtime.gateway import (
    EduGradeWorkerClient,
    GatewayRequestError,
    SessionRefreshError,
    trusted_gateway_url,
)
from edugrade_worker_runtime.gateway import (
    open_gateway_request as _open_request,
)
from edugrade_worker_runtime.tracing import (
    include_claim_trace,
    internal_request_headers,
)

PAPER_IMPORT_COMPLETION_TIMEOUT_SECONDS = 720
WORKER_TASK_CLAIM_PATH = "/api/v1/internal/worker/tasks/claim"
WORKER_SERVICE = "ocr-worker"


class APIError(GatewayRequestError):
    pass


class AuthenticationError(APIError):
    pass


@dataclass
class EduGradeClient(EduGradeWorkerClient):
    _file_downloads: WorkerFileDownloads = field(default_factory=WorkerFileDownloads, init=False, repr=False)

    def login(self, *, timeout: float | None = None) -> None:
        response = self._request(
            "POST",
            "/api/v1/auth/token",
            {
                "tenant_code": self.tenant_code,
                "username": self.username,
                "password": self.password,
                "client_type": "service",
                "device_name": "OCR Worker",
            },
            require_auth=False,
            timeout=60 if timeout is None else timeout,
        )
        token = response.get("access_token")
        if not isinstance(token, str) or not token:
            raise AuthenticationError("login response did not include access_token")
        self.token = token

    def list_pending(self, limit: int) -> list[dict[str, Any]]:
        response = self._request("GET", f"/api/v1/ocr-tasks/pending?limit={limit}")
        tasks = response.get("tasks", [])
        return tasks if isinstance(tasks, list) else []

    def claim_tasks(self, worker_instance_id: str, limit: int, lease_seconds: int) -> list[dict[str, Any]]:
        return self._claim("ocr", worker_instance_id, limit, lease_seconds)

    def claim_math_tasks(self, worker_instance_id: str, lease_seconds: int) -> list[dict[str, Any]]:
        return self._claim("math-understanding", worker_instance_id, 1, lease_seconds)

    def claim_paper_formula_tasks(self, worker_instance_id: str, lease_seconds: int) -> list[dict[str, Any]]:
        return self._claim("paper-formula", worker_instance_id, 1, lease_seconds)

    def claim_math_verification_tasks(self, worker_instance_id: str, lease_seconds: int) -> list[dict[str, Any]]:
        return self._claim("math-verification", worker_instance_id, 1, lease_seconds)

    def _claim(
        self, queue_name: str, worker_instance_id: str, limit: int, lease_seconds: int,
    ) -> list[dict[str, Any]]:
        response = self._request(
            "POST",
            WORKER_TASK_CLAIM_PATH,
            {
                "queue_name": queue_name,
                "worker_service": WORKER_SERVICE,
                "worker_instance_id": worker_instance_id,
                "limit": limit,
                "lease_seconds": lease_seconds,
            },
            claim_key="tasks",
        )
        tasks = response.get("tasks", [])
        return tasks if isinstance(tasks, list) else []

    def get_math_verification_input(self, lease: TaskLeaseContext) -> dict[str, Any]:
        return self._request("GET", f"/api/v1/internal/math-verification/tasks/{lease.task_id}/input", lease=lease)

    def complete_math_verification_task(self, lease: TaskLeaseContext, payload: dict[str, Any]) -> None:
        self._request(
            "POST", f"/api/v1/internal/math-verification/tasks/{lease.task_id}/complete",
            {**payload, "lease_token": lease.lease_token}, lease=lease,
        )

    def fail_math_verification_task(self, lease: TaskLeaseContext, payload: dict[str, Any]) -> None:
        self._request(
            "POST", f"/api/v1/internal/math-verification/tasks/{lease.task_id}/failure",
            {**payload, "lease_token": lease.lease_token}, lease=lease,
        )

    def get_math_task_input(self, lease: TaskLeaseContext) -> dict[str, Any]:
        return self._request("GET", f"/api/v1/internal/math-understanding/tasks/{lease.task_id}/input", lease=lease)

    def recognize_vision(
        self, lease: TaskLeaseContext, operation: str, image: bytes, expected_model_revision: str,
    ) -> dict[str, Any]:
        # 网关从本次租约读取租户和合法操作。请求体不携带租户、模型端点或供应商凭据。
        payload = {"operation": operation, "image_base64": base64.b64encode(image).decode("ascii")}
        if expected_model_revision:
            payload["expected_model_revision"] = expected_model_revision
        return self._request(
            "POST", f"/api/v1/internal/worker/tasks/{lease.task_id}/ocr-vision", payload,
            timeout=120, lease=lease,
        )

    def complete_math_task(
        self,
        lease: TaskLeaseContext,
        artifact: dict[str, Any],
        duration_ms: int,
    ) -> None:
        self._request(
            "POST",
            f"/api/v1/internal/math-understanding/tasks/{lease.task_id}/complete",
            {"lease_token": lease.lease_token, "duration_ms": duration_ms, "artifact": artifact},
            lease=lease,
        )

    def fail_runtime_task(
        self,
        lease: TaskLeaseContext,
        error_code: str,
        retryable: bool,
        duration_ms: int,
    ) -> None:
        self._request(
            "POST",
            f"/api/v1/internal/worker/tasks/{lease.task_id}/failure",
            {
                "lease_token": lease.lease_token,
                "retryable": retryable,
                "error_code": error_code,
                "error_detail": {},
                "duration_ms": duration_ms,
            },
            lease=lease,
            idempotency_key=lease.failure_idempotency_key(),
        )

    # 进度显式按名称传递，旧位置参数不能被误当成续约进度。
    def heartbeat_task(
        self,
        lease: TaskLeaseContext,
        lease_seconds: int,
        timeout_seconds: float,
        *,
        progress: dict[str, Any] | None = None,
    ) -> None:
        self._request(
            "POST",
            f"/api/v1/internal/worker/tasks/{lease.task_id}/heartbeat",
            {
                "lease_token": lease.lease_token,
                "worker_service": lease.worker_service,
                "worker_instance_id": lease.worker_id,
                "state": "running",
                "progress": progress or {},
                "lease_seconds": lease_seconds,
            },
            lease=lease,
            timeout=timeout_seconds,
        )

    def start_task(self, task_id: str, lease: TaskLeaseContext) -> None:
        self._request("POST", f"/api/v1/ocr-tasks/{task_id}/start", {}, lease=lease)

    def get_task_input(self, task_id: str, lease: TaskLeaseContext) -> dict[str, Any]:
        return self._request("GET", f"/api/v1/ocr-tasks/{task_id}/input", lease=lease)

    def complete_task(self, task_id: str, lease: TaskLeaseContext, payload: dict[str, Any]) -> None:
        # OCR 业务任务和运行时任务各有 ID。网关使用后者校验结果归属。
        self._request(
            "POST", f"/api/v1/ocr-tasks/{task_id}/results",
            {**payload, "runtime_task_id": lease.task_id, "runtime_lease_token": lease.lease_token}, lease=lease,
        )

    def fail_task(
        self,
        task_id: str,
        lease: TaskLeaseContext,
        message: str,
        retryable: bool,
    ) -> None:
        self._request(
            "POST",
            f"/api/v1/ocr-tasks/{task_id}/failure",
            {
                "error_message": message,
                "runtime_task_id": lease.task_id,
                "runtime_lease_token": lease.lease_token,
                "retryable": retryable,
            },
            lease=lease,
        )

    def complete_paper_import_ocr(self, import_id: str, lease: TaskLeaseContext, payload: dict[str, Any]) -> None:
        # 网关在持久化 OCR 结果后，通过模型解析题目。
        # 本地 CPU 对整份试卷进行推理可能正常耗时
        # 数分钟，因此这个终态回调不能沿用通用的
        # 60 秒控制面超时。
        self._request(
            "POST",
            f"/api/v1/internal/paper-imports/{import_id}/ocr-result",
            {**payload, "task_id": lease.task_id, "lease_token": lease.lease_token},
            lease=lease,
            timeout=PAPER_IMPORT_COMPLETION_TIMEOUT_SECONDS,
        )

    def complete_paper_import_formula(self, import_id: str, lease: TaskLeaseContext, payload: dict[str, Any]) -> None:
        self._request(
            "POST", f"/api/v1/internal/paper-imports/{import_id}/formula-result",
            {**payload, "task_id": lease.task_id, "lease_token": lease.lease_token},
            lease=lease, timeout=PAPER_IMPORT_COMPLETION_TIMEOUT_SECONDS,
        )

    # 详情与耗时按名称传递，旧位置参数不能误绑到失败终态字段。
    def fail_paper_import(
        self,
        import_id: str,
        lease: TaskLeaseContext,
        error_code: str,
        retryable: bool,
        *,
        error_detail: dict[str, Any] | None = None,
        duration_ms: int = 0,
    ) -> None:
        self._request("POST", f"/api/v1/internal/paper-imports/{import_id}/failure", {
            "task_id": lease.task_id, "lease_token": lease.lease_token, "retryable": retryable,
            "error_code": error_code, "error_detail": error_detail or {}, "duration_ms": duration_ms,
        }, lease=lease)

    def download(self, url: str, lease: TaskLeaseContext) -> bytes:
        # 票据请求与网关代理下载共用此请求的租约头，其他任务的心跳不会改变文件访问身份。
        req = self._build_request("GET", url, None, lease=lease)
        try:
            with self._file_downloads.open(req, self._open, MAX_DOCUMENT_RESPONSE_BYTES, timeout=60) as (response, expected):
                return read_file_response(response, MAX_DOCUMENT_RESPONSE_BYTES, expected=expected)
        except error.HTTPError as exc:
            exc.close()
            if exc.code == 401:
                raise AuthenticationError(f"download unauthorized: {exc.code}") from exc
            raise APIError(f"download failed: {exc.code}", status_code=exc.code) from exc
        except ResponseValidationError as exc:
            # 响应过大或内容不合法不会因重试而变有效；与暂时网络故障分别标记。
            raise APIError("download response is invalid", retryable=False) from exc
        except OSError as exc:
            raise APIError("download failed", retryable=True) from exc

    def _request(
        self,
        method: str,
        path: str,
        payload: dict[str, Any] | None = None,
        require_auth: bool = True,
        timeout: float = 60,
        *,
        lease: TaskLeaseContext | None = None,
        claim_key: str | None = None,
        idempotency_key: str | None = None,
    ) -> dict[str, Any]:
        req = self._build_request(
            method,
            path,
            payload if method != "GET" else None,
            require_auth=require_auth,
            lease=lease,
        )
        if idempotency_key is not None:
            req.add_header("Idempotency-Key", idempotency_key)
        try:
            with self._open(req, timeout=timeout, authenticate=require_auth) as response:
                raw = read_json_response(response)
        except error.HTTPError as exc:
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
        self,
        method: str,
        path_or_url: str,
        payload: dict[str, Any] | None,
        require_auth: bool = True,
        *,
        lease: TaskLeaseContext | None = None,
    ) -> request.Request:
        # 附带令牌前先校验初始目标同源；任务权限来自租约头，不发送调用方指定的租户头。
        try:
            url = trusted_gateway_url(self.base_url, path_or_url)
        except GatewayRequestError as exc:
            raise APIError(str(exc), retryable=False) from exc
        body = None if payload is None else json.dumps(payload).encode("utf-8")
        headers = {"Accept": "application/json", **internal_request_headers(lease.trace_id if require_auth and lease else None)}
        if payload is not None:
            headers["Content-Type"] = "application/json"
        if require_auth:
            if self.token:
                headers["Authorization"] = f"Bearer {self.token}"
            # 登录和认领不携带任务租约；任务请求只使用调用方显式传入的当前租约。
            if lease is not None:
                headers.update(lease.capability_headers())
        return request.Request(url, data=body, headers=headers, method=method)

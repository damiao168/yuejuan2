from __future__ import annotations

import hashlib
import json
import math
import threading
import time
from collections.abc import Callable
from dataclasses import dataclass, field
from typing import Self

from .health import WorkerHealth, active_worker_health
from .tracing import validated_trace_id

LEASE_LOST_HTTP_STATUSES = frozenset({403, 404, 409})


@dataclass(frozen=True, slots=True)
class TaskLeaseContext:
    """记录一次任务认领的租约身份和追踪信息，供心跳和业务请求共用。"""

    task_id: str
    lease_token: str = field(repr=False)
    worker_service: str
    worker_id: str
    trace_id: str | None = None

    def __post_init__(self) -> None:
        object.__setattr__(self, "trace_id", validated_trace_id(self.trace_id))

    def capability_headers(self) -> dict[str, str]:
        # 追踪值只用于关联日志，不能参与租约授权。
        return {
            "X-EduGrade-Worker-Task-ID": self.task_id,
            "X-EduGrade-Worker-Lease-Token": self.lease_token,
            "X-EduGrade-Worker-Service": self.worker_service,
            "X-EduGrade-Worker-Instance-ID": self.worker_id,
        }

    def failure_idempotency_key(self) -> str:
        """通用任务失败由网关按键检查重放。同一租约复用键，重新认领后使用新键。"""
        identity = json.dumps([self.task_id, self.lease_token], separators=(",", ":"))
        return "worker-failure:" + hashlib.sha256(identity.encode("utf-8")).hexdigest()


def validate_lease_timing(lease_seconds: int, heartbeat_interval: float, heartbeat_timeout: float) -> None:
    if lease_seconds < 30 or lease_seconds > 3600:
        raise ValueError("lease_seconds must be between 30 and 3600")
    if not math.isfinite(heartbeat_interval) or not math.isfinite(heartbeat_timeout):
        raise ValueError("heartbeat interval and timeout must be finite")
    if heartbeat_interval <= 0 or heartbeat_timeout <= 0:
        raise ValueError("heartbeat interval and timeout must be greater than zero")
    if heartbeat_interval >= lease_seconds:
        raise ValueError("heartbeat_interval must be shorter than lease_seconds")
    if heartbeat_interval + heartbeat_timeout >= lease_seconds:
        raise ValueError("heartbeat interval plus timeout must be shorter than the lease")


def lease_is_lost(exc: Exception) -> bool:
    return getattr(exc, "status_code", None) in LEASE_LOST_HTTP_STATUSES


class LeaseHeartbeat:
    """Renew one worker lease and tolerate transient failures while it is safe.

    A 403/404/409 is an authoritative loss of ownership. Transport, 429, and
    5xx failures are retried until there is no longer enough time to renew
    before the last successful lease expires.
    """

    def __init__(
        self,
        *,
        send: Callable[[], None],
        interval: float,
        lease_seconds: int,
        request_timeout: float,
        thread_name: str,
    ) -> None:
        validate_lease_timing(lease_seconds, interval, request_timeout)
        # 子类可能用 _send 方法实现请求；回调字段另命名，避免覆盖该绑定方法。
        self._send_callback = send
        self.interval = interval
        self.lease_seconds = lease_seconds
        self.request_timeout = request_timeout
        self.thread_name = thread_name
        self._stop = threading.Event()
        self._thread: threading.Thread | None = None
        self._error: Exception | None = None
        self._last_success = time.monotonic()
        self._worker_health: WorkerHealth | None = None

    def __enter__(self) -> Self:
        # 后台线程不会继承轮询上下文，续租开始前捕获当前 Worker 的健康标记。
        self._worker_health = active_worker_health.get()
        # 先同步确认能续租，再让调用方开始处理；首次失败不交给后台线程吞掉。
        self._renew()
        self._thread = threading.Thread(target=self._run, name=self.thread_name, daemon=True)
        self._thread.start()
        return self

    def __exit__(self, exc_type: object, _exc: object, _traceback: object) -> None:
        try:
            self.stop()
        except Exception:
            # 业务本身已抛错时保留原异常，避免清理错误覆盖真正的失败原因。
            if exc_type is None:
                raise

    def stop(self, raise_on_error: bool = True) -> None:
        self._stop.set()
        thread = self._thread
        if thread is None:
            return
        thread.join(timeout=self.request_timeout + 0.5)
        if thread.is_alive():
            raise RuntimeError("heartbeat request did not stop within its bounded timeout")
        self._thread = None
        if raise_on_error:
            self.raise_if_failed()

    def raise_if_failed(self) -> None:
        if self._error is not None:
            raise self._error

    def _run(self) -> None:
        while not self._stop.wait(self.interval):
            try:
                self._renew()
            except Exception as exc:  # noqa: BLE001 - 传输层可能抛出不同类型的失败。
                if lease_is_lost(exc) or self._renewal_window_exhausted():
                    self._error = exc
                    return

    def _renew(self) -> None:
        self._send_callback()
        self._last_success = time.monotonic()
        # 持有活跃租约的长任务在轮询暂停时仍可报告健康。已停止续租的任务忽略迟到的响应。
        if self._worker_health is not None and not self._stop.is_set():
            self._worker_health.record()

    def _renewal_window_exhausted(self) -> bool:
        # 秒数预算须容纳下一次等待和完整请求；单调时钟不受系统时间校准影响。
        elapsed = time.monotonic() - self._last_success
        return elapsed + self.interval + self.request_timeout >= self.lease_seconds

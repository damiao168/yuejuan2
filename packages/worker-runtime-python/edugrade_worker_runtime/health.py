from __future__ import annotations

import logging
import math
import os
import stat
import time
from contextvars import ContextVar
from pathlib import Path
from threading import Lock

LOGGER = logging.getLogger(__name__)
DEFAULT_MAX_AGE = "120"


def _check_marker_parent(marker: Path) -> None:
    # 共享临时目录允许其他进程写入，不能用其中的标记判断 Worker 健康。
    if os.name != "nt" and marker.parent.stat().st_mode & stat.S_IWOTH:
        raise OSError("health marker directory must not be world-writable")


def mark_healthy(path: str) -> None:
    marker = Path(path)
    _check_marker_parent(marker)
    marker.touch(exist_ok=True)


def is_healthy(path: str, max_age: float, *, now: float | None = None) -> bool:
    if not path or not math.isfinite(max_age) or max_age <= 0:
        return False
    marker = Path(path)
    try:
        _check_marker_parent(marker)
        metadata = marker.lstat()
    except OSError:
        return False
    if not stat.S_ISREG(metadata.st_mode):
        return False
    # 用纳秒做差，避免把刚写入的标记误判为未来时间。时钟回拨时，未来标记视为不健康。
    age = (time.time_ns() - metadata.st_mtime_ns) / 1_000_000_000 if now is None else now - metadata.st_mtime
    return 0 <= age <= max_age


def check_health(path: str, max_age: str) -> bool:
    try:
        return is_healthy(path, float(max_age))
    except ValueError:
        return False


class WorkerHealth:
    """记录最近一次成功轮询或活跃任务续租，供容器探针读取。"""

    def __init__(self, path: str) -> None:
        self.path = path
        self._lock = Lock()
        self._write_failed = False

    def reset(self) -> None:
        marker = Path(self.path)
        try:
            _check_marker_parent(marker)
            # Docker 重启可能复用文件系统；本进程开始轮询前先去掉旧进程的记录。
            marker.unlink(missing_ok=True)
        except (OSError, ValueError) as exc:
            self._log_write_failure(exc)

    def record(self) -> None:
        with self._lock:
            try:
                mark_healthy(self.path)
                self._write_failed = False
            except (OSError, ValueError) as exc:
                # 本地标记故障会被探针发现，不能让已成功的远端操作进入重试。
                self._log_write_failure(exc)

    def _log_write_failure(self, exc: Exception) -> None:
        if not self._write_failed:
            LOGGER.warning("worker health marker update failed", extra={"error_type": type(exc).__name__})
            self._write_failed = True


active_worker_health: ContextVar[WorkerHealth | None] = ContextVar("active_worker_health", default=None)

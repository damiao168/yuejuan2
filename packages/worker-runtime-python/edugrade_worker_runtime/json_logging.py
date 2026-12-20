from __future__ import annotations

import json
import logging
import math
import traceback
from datetime import UTC, datetime
from pathlib import PurePath

from .tracing import validated_trace_id

_SAFE_FIELDS = (
    "worker_id", "task_id", "error_code", "error_type", "report_error_type", "status_code",
    "attempt", "retry_after_seconds", "duration_ms", "download_duration_ms", "decode_duration_ms",
    "ocr_duration_ms", "page_count", "region_count", "result_block_count", "model_version", "config_hash",
)


class WorkerJSONFormatter(logging.Formatter):
    def __init__(self, worker_id: str) -> None:
        super().__init__()
        self.worker_id = worker_id

    def format(self, record: logging.LogRecord) -> str:
        event: dict[str, object] = {
            "time": datetime.fromtimestamp(record.created, UTC).isoformat(timespec="milliseconds"),
            "level": record.levelname.lower(),
            "logger": record.name,
            "message": record.getMessage(),
            "worker_id": self.worker_id,
        }
        for key in _SAFE_FIELDS:
            value = record.__dict__.get(key)
            if isinstance(value, str):
                event[key] = value[:256]
            elif isinstance(value, (bool, int)) or (isinstance(value, float) and math.isfinite(value)):
                event[key] = value
        trace_id = validated_trace_id(record.__dict__.get("trace_id"))
        if trace_id is not None:
            event["trace_id"] = trace_id
        if record.exc_info and record.exc_info[0] is not None:
            event.setdefault("error_type", record.exc_info[0].__name__)
            # 例外正文可能包含 HTTP 响应或源文件标识，只保留异常类型与最后八层调用位置。
            frames = traceback.extract_tb(record.exc_info[2], limit=-8)
            event["stack"] = [f"{PurePath(frame.filename).name}:{frame.lineno} {frame.name}" for frame in frames]
        return json.dumps(event, ensure_ascii=False, allow_nan=False)


def configure_json_logging(worker_id: str) -> None:
    """为 Worker 进程统一输出每行一条 JSON；调用方仍需避免把凭据写入消息。"""
    handler = logging.StreamHandler()
    handler.setFormatter(WorkerJSONFormatter(worker_id))
    logging.basicConfig(level=logging.INFO, handlers=[handler])

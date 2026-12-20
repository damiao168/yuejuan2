from __future__ import annotations

import re
from typing import Any
from uuid import uuid4

_TRACE_HEADER = "X-Trace-ID"
_TRACE_ID = re.compile(r"[0-9a-fA-F]{32}")


def validated_trace_id(value: object) -> str | None:
    # 和网关使用相同的格式，拒绝全零及其他可能包含业务字段的值。
    if isinstance(value, str) and _TRACE_ID.fullmatch(value) and value != "0" * 32:
        return value
    return None


def internal_request_headers(trace_id: object = None) -> dict[str, str]:
    # 在请求对象创建时分配一次；会话刷新后重放同一请求时保留原 ID。
    headers = {"X-Request-ID": uuid4().hex}
    value = validated_trace_id(trace_id)
    if value is not None:
        headers[_TRACE_HEADER] = value
    return headers


def include_claim_trace(payload: Any, claim_key: str | None, headers: Any) -> Any:
    if claim_key is None or not isinstance(payload, dict):
        return payload
    tasks = payload.get(claim_key)
    if not isinstance(tasks, list):
        return payload
    # 网关尚未持久化任务的入队 trace。旧响应沿用认领请求的 trace，同一批任务可共享该值。
    response_trace = validated_trace_id(headers.get(_TRACE_HEADER)) if headers is not None else None
    for task in tasks:
        if isinstance(task, dict):
            trace_id = validated_trace_id(task.get("trace_id")) or response_trace
            if trace_id is None:
                task.pop("trace_id", None)
            else:
                task["trace_id"] = trace_id
    return payload

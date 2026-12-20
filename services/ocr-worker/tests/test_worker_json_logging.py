import json
import logging
import sys

from edugrade_worker_runtime.json_logging import WorkerJSONFormatter


def test_worker_json_record_preserves_fields_without_exception_details() -> None:
    logger = logging.getLogger("worker-test")
    exc_info = None
    try:
        raise ValueError("sensitive provider response")
    except ValueError:
        exc_info = sys.exc_info()
    record = logger.makeRecord(
        logger.name,
        logging.ERROR,
        __file__,
        1,
        "批次 %d 处理失败\n将重试",
        (1,),
        exc_info,
        extra={
            "task_id": "task-1", "duration_ms": 42, "download_duration_ms": float("inf"),
            "worker_id": "replica-2", "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736", "error_code": "test-failure",
            "password": "sensitive credential", "response_body": {"contents": "sensitive student content"},
        },
    )
    record.created = 0
    line = WorkerJSONFormatter("fallback-worker").format(record)
    assert len(line.splitlines()) == 1
    parsed = json.loads(line)
    assert parsed.pop("stack")[0].endswith("test_worker_json_record_preserves_fields_without_exception_details")
    assert parsed == {
        "time": "1970-01-01T00:00:00.000+00:00",
        "level": "error",
        "logger": "worker-test",
        "message": "批次 1 处理失败\n将重试",
        "task_id": "task-1",
        "duration_ms": 42,
        "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736",
        "worker_id": "replica-2",
        "error_code": "test-failure",
        "error_type": "ValueError",
    }
    assert "sensitive" not in line


def test_worker_json_record_inherits_configured_worker_identity() -> None:
    record = logging.LogRecord("worker-test", logging.INFO, __file__, 1, "ready", (), None)
    parsed = json.loads(WorkerJSONFormatter("fallback-worker").format(record))
    assert parsed["worker_id"] == "fallback-worker"
    assert "stack" not in parsed


def test_worker_json_record_drops_invalid_trace_id() -> None:
    record = logging.LogRecord("worker-test", logging.INFO, __file__, 1, "ready", (), None)
    record.trace_id = "not a trace id"
    assert "trace_id" not in json.loads(WorkerJSONFormatter("worker").format(record))

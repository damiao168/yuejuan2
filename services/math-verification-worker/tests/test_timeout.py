import json
import multiprocessing
import os
import pickle
import socket
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

import pytest
from math_verification_worker import server
from math_verification_worker.process_pool import WarmProcessPool, _read_message
from math_verification_worker.verifier import VerificationError


def test_timeout_returns_unknown():
    children_before = {child.pid for child in multiprocessing.active_children()}
    started = time.monotonic()
    result = server.run_bounded("__test_sleep__", {"seconds": 2}, 0.05)
    assert result["status"] == "uncertain"
    assert result["reason_code"] == "verification_timeout"
    assert time.monotonic() - started < 3
    assert {child.pid for child in multiprocessing.active_children()} == children_before


def _large_ast(count, start=0):
    if count == 1:
        suffix = "".join(chr(97 + (start // (26 ** position)) % 26) for position in range(3))
        return {"kind": "symbol", "value": "x" * 29 + suffix}
    half = count // 2
    return {"kind": "operator", "value": "+", "children": [_large_ast(half, start), _large_ast(count - half, start + half)]}


# 真实 spawn 返回超过传输缓冲区的响应，验证父进程持续读取分段结果。
def test_spawn_delivers_a_result_larger_than_the_pipe_buffer():
    payload = {"ast": _large_ast(1024)}
    assert len(json.dumps(payload).encode()) < server.MAX_BODY
    expected = server._execute("normalize", payload)
    assert len(pickle.dumps(("ok", expected))) > 128 * 1024
    children_before = {child.pid for child in multiprocessing.active_children()}
    started = time.monotonic()
    result = server.run_bounded("normalize", payload, 15)
    assert result == expected
    assert time.monotonic() - started < 15
    assert {child.pid for child in multiprocessing.active_children()} == children_before


def test_spawn_error_is_reported_and_child_is_reaped():
    children_before = {child.pid for child in multiprocessing.active_children()}
    with pytest.raises(VerificationError, match="unknown operation"):
        server.run_bounded("unsupported", {}, 10)
    assert {child.pid for child in multiprocessing.active_children()} == children_before


def test_worker_remains_usable_after_timeouts():
    children_before = {child.pid for child in multiprocessing.active_children()}
    for _ in range(3):
        result = server.run_bounded("__test_sleep__", {"seconds": 2}, 0.01)
        assert result["reason_code"] == "verification_timeout"
    assert server.run_bounded("normalize", {"latex": "0.1+0.2"}, 10)["canonical"] == "3/10"
    assert {child.pid for child in multiprocessing.active_children()} == children_before


def _pool_test_operation(operation, payload):
    if operation == "hold":
        started = Path(payload["started"])
        ready = started.with_suffix(".tmp")
        ready.write_text(str(os.getpid()), encoding="ascii")
        ready.replace(started)
        release = Path(payload["release"])
        while not release.exists():
            time.sleep(0.01)
    elif operation == "crash":
        os._exit(4)
    return {"pid": os.getpid()}


def _wait_for_path(path):
    deadline = time.monotonic() + 10
    while not path.exists() and time.monotonic() < deadline:
        time.sleep(0.01)
    return int(path.read_text(encoding="ascii"))


def test_pool_reuses_a_child_then_recycles_at_the_task_limit():
    children_before = {child.pid for child in multiprocessing.active_children()}
    with WarmProcessPool(_pool_test_operation, max_workers=1, max_tasks_per_child=2) as pool:
        first = pool.run("pid", {}, 10)["pid"]
        assert pool.run("pid", {}, 10)["pid"] == first
        replacement = pool.run("pid", {}, 15)["pid"]
        assert replacement != first
        assert {child.pid for child in multiprocessing.active_children()} == children_before | {replacement}
    assert {child.pid for child in multiprocessing.active_children()} == children_before


def test_pool_timeout_reaps_only_the_expired_child(tmp_path):
    hung_started = tmp_path / "hung.started"
    other_started = tmp_path / "other.started"
    release = tmp_path / "other.release"
    children_before = {child.pid for child in multiprocessing.active_children()}
    with WarmProcessPool(_pool_test_operation, max_workers=2) as pool, ThreadPoolExecutor(2) as calls:
        other = calls.submit(pool.run, "hold", {"started": str(other_started), "release": str(release)}, 15)
        other_pid = _wait_for_path(other_started)
        expired = calls.submit(
            pool.run, "hold", {"started": str(hung_started), "release": str(tmp_path / "never.release")}, 1,
        )
        expired_pid = _wait_for_path(hung_started)
        assert expired_pid != other_pid
        assert expired.result(timeout=4)["reason_code"] == "verification_timeout"
        # 另一项任务一直占用原进程。新请求只能由回收后预热的替代进程处理。
        replacement = pool.run("pid", {}, 10)["pid"]
        assert replacement not in (other_pid, expired_pid)
        assert not other.done()
        release.touch()
        assert other.result(timeout=4)["pid"] == other_pid
        assert {child.pid for child in multiprocessing.active_children()} == children_before | {other_pid, replacement}
    assert {child.pid for child in multiprocessing.active_children()} == children_before


def test_pool_queue_wait_uses_the_same_request_deadline(tmp_path):
    started = tmp_path / "active.started"
    release = tmp_path / "active.release"
    with WarmProcessPool(_pool_test_operation, max_workers=1) as pool, ThreadPoolExecutor(1) as calls:
        current = calls.submit(pool.run, "hold", {"started": str(started), "release": str(release)}, 10)
        original_pid = _wait_for_path(started)
        assert pool.run("pid", {}, 0.05)["reason_code"] == "verification_timeout"
        release.touch()
        assert current.result(timeout=4)["pid"] == original_pid
        assert pool.run("pid", {}, 10)["pid"] == original_pid


def test_pool_replaces_a_child_that_exits_without_a_response():
    with WarmProcessPool(_pool_test_operation, max_workers=1) as pool:
        original_pid = pool.run("pid", {}, 10)["pid"]
        assert pool.run("crash", {}, 10)["reason_code"] == "verification_failed"
        assert pool.run("pid", {}, 10)["pid"] != original_pid


def test_ipc_deadline_also_applies_after_a_partial_result_frame():
    receiver, sender = socket.socketpair()
    with receiver, sender:
        sender.sendall((512).to_bytes(4, "big") + b"incomplete")
        with pytest.raises(TimeoutError):
            _read_message(receiver, time.monotonic() + 0.02)

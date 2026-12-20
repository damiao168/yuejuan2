from __future__ import annotations

import logging
import multiprocessing
import pickle
import socket
import time
from collections.abc import Callable
from concurrent.futures import ThreadPoolExecutor
from queue import Empty, Queue
from threading import Event, Lock
from typing import Any, Self

from .verifier import VerificationError

LOGGER = logging.getLogger(__name__)
STARTUP_TIMEOUT = 20
Operation = Callable[[str, dict[str, object]], dict[str, object]]
Initializer = Callable[[], None]


def _remaining(deadline: float) -> float:
    remaining = deadline - time.monotonic()
    if remaining <= 0:
        raise TimeoutError
    return remaining


def _read_exact(peer: socket.socket, size: int, deadline: float | None) -> bytearray:
    result = bytearray()
    while len(result) < size:
        if deadline is not None:
            peer.settimeout(_remaining(deadline))
        chunk = peer.recv(min(size - len(result), 65_536))
        if not chunk:
            raise EOFError
        result.extend(chunk)
    return result


def _read_message(peer: socket.socket, deadline: float | None = None) -> Any:
    size = int.from_bytes(_read_exact(peer, 4, deadline), "big")
    return pickle.loads(_read_exact(peer, size, deadline))


def _write_message(peer: socket.socket, value: Any, deadline: float | None = None) -> None:
    # 仅在父进程和本次 spawn 的子进程间使用私有套接字，HTTP 客户端不能直接发送 pickle。
    data = pickle.dumps(value, protocol=pickle.HIGHEST_PROTOCOL)
    for part in (len(data).to_bytes(4, "big"), data):
        if deadline is not None:
            peer.settimeout(_remaining(deadline))
        peer.sendall(part)


def _child_main(peer: socket.socket, execute: Operation, initializer: Initializer | None) -> None:
    with peer:
        if initializer is not None:
            initializer()
        # Python 导入 SymPy、完成首次计算后才回报就绪。
        try:
            peer.sendall(b"\0")
            while True:
                operation, payload = _read_message(peer)
                try:
                    result = ("ok", execute(operation, payload))
                except Exception as exc:  # noqa: BLE001 - 子进程只通过 IPC 返回结构化错误。
                    result = ("error", type(exc).__name__, str(exc))
                _write_message(peer, result)
        except (EOFError, OSError):
            return


class _Child:
    def __init__(self, execute: Operation, deadline: float, initializer: Initializer | None = None) -> None:
        self.peer, child_peer = socket.socketpair()
        self.process = multiprocessing.get_context("spawn").Process(
            target=_child_main, args=(child_peer, execute, initializer), daemon=True,
        )
        self.completed = 0
        try:
            with child_peer:
                # Windows 的 socketpair 经回环 TCP 建立。验证接受的连接确实来自配对端。
                if self.peer.getpeername() != child_peer.getsockname():
                    raise OSError("math verification IPC peer mismatch")
                self.process.start()
            if _read_exact(self.peer, 1, deadline) != b"\0":
                raise OSError("math verification child did not report readiness")
        except BaseException:
            self.close()
            raise

    def request(self, operation: str, payload: dict[str, object], deadline: float) -> tuple:
        # 读到包头并不代表结果完整。发送和逐段接收均使用同一个请求截止时间。
        _write_message(self.peer, (operation, payload), deadline)
        result = _read_message(self.peer, deadline)
        _remaining(deadline)
        self.completed += 1
        return result

    def close(self) -> None:
        try:
            self.peer.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        self.peer.close()
        if self.process.pid is not None:
            if self.process.is_alive():
                self.process.kill()
            self.process.join(1)
            if self.process.is_alive():
                raise RuntimeError("math verification child could not be reaped")
        self.process.close()


def _uncertain(reason: str) -> dict[str, object]:
    return {"status": "uncertain", "relation": "unknown", "reason_code": reason}


def _result(item: tuple) -> dict[str, object]:
    if item[0] == "ok":
        return item[1]
    raise VerificationError(item[2])


def run_single(execute: Operation, operation: str, payload: dict[str, object], seconds: float) -> dict[str, object]:
    deadline = time.monotonic() + max(0, seconds)
    try:
        child = _Child(execute, deadline)
        try:
            return _result(child.request(operation, payload, deadline))
        finally:
            child.close()
    except TimeoutError:
        return _uncertain("verification_timeout")
    except (EOFError, OSError):
        return _uncertain("verification_failed")


class WarmProcessPool:
    """每个子进程同一时间只处理一项请求，独立回收超时或达到轮换上限的子进程。"""

    def __init__(
        self,
        execute: Operation,
        *,
        initializer: Initializer | None = None,
        max_workers: int = 2,
        max_tasks_per_child: int = 200,
    ) -> None:
        if max_workers <= 0 or max_tasks_per_child <= 0:
            raise ValueError("math verification pool limits must be positive")
        self._execute = execute
        self._initializer = initializer
        self._max_workers = max_workers
        self._max_tasks_per_child = max_tasks_per_child
        self._idle: Queue[_Child] = Queue(maxsize=max_workers)
        self._children: set[_Child] = set()
        self._stopped = Event()
        self._lock = Lock()
        self._supervisor = ThreadPoolExecutor(max_workers=max_workers, thread_name_prefix="math-verification-child")

    def __enter__(self) -> Self:
        try:
            initial = [self._supervisor.submit(self._start_child) for _ in range(self._max_workers)]
            for started in initial:
                started.result()
            return self
        except BaseException:
            self.close()
            raise

    def __exit__(self, *_exc: object) -> None:
        self.close()

    def close(self) -> None:
        with self._lock:
            self._stopped.set()
        self._supervisor.shutdown()
        for child in self._children:
            child.close()
        self._children.clear()

    def run(self, operation: str, payload: dict[str, object], seconds: float) -> dict[str, object]:
        deadline = time.monotonic() + max(0, seconds)
        try:
            child = self._idle.get(timeout=_remaining(deadline))
        except (Empty, TimeoutError):
            return _uncertain("verification_timeout")
        reusable = True
        try:
            _remaining(deadline)
            reusable = False
            item = child.request(operation, payload, deadline)
            reusable = child.completed < self._max_tasks_per_child
            return _result(item)
        except TimeoutError:
            return _uncertain("verification_timeout")
        except (EOFError, OSError):
            return _uncertain("verification_failed")
        finally:
            with self._lock:
                if not self._stopped.is_set():
                    if reusable:
                        self._idle.put_nowait(child)
                    else:
                        self._supervisor.submit(self._replace_child, child)

    def _start_child(self) -> None:
        child = _Child(self._execute, time.monotonic() + STARTUP_TIMEOUT, self._initializer)
        with self._lock:
            self._children.add(child)
            if not self._stopped.is_set():
                self._idle.put_nowait(child)

    def _replace_child(self, child: _Child) -> None:
        try:
            # 被中断的连接可能只传了一半消息。丢弃该连接，回收旧子进程后才启动替代进程。
            child.close()
        except (OSError, RuntimeError):
            LOGGER.exception("math verification child could not be reaped")
            return
        with self._lock:
            self._children.remove(child)
        while not self._stopped.is_set():
            try:
                self._start_child()
                return
            except (EOFError, OSError):
                LOGGER.exception("math verification child replacement failed")
                self._stopped.wait(1)

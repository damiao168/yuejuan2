from __future__ import annotations

import os
import random
import select
import signal
import socket
import time
from collections.abc import Callable, Iterator, Sequence
from concurrent.futures import Future, ThreadPoolExecutor
from contextlib import ExitStack, contextmanager
from contextvars import copy_context
from threading import current_thread, main_thread
from types import FrameType
from typing import Self, TypeVar

from .health import WorkerHealth, active_worker_health

_Task = TypeVar("_Task")


class WorkerLoopRunner:
    """在轮询线程领取任务，收到停机信号后排空已经领取的任务。"""

    def __init__(self, poll_interval: float, wake_reader: socket.socket, wake_writer: socket.socket) -> None:
        self.poll_interval = poll_interval
        self._wake_reader = wake_reader
        self._wake_writer = wake_writer
        self._stopping = False

    @property
    def stopping(self) -> bool:
        return self._stopping

    @classmethod
    @contextmanager
    def handling_signals(cls, poll_interval: float, *, health_file: str | None = None) -> Iterator[Self]:
        wake_reader, wake_writer = socket.socketpair()
        with wake_reader, wake_writer, ExitStack() as handlers:
            wake_reader.setblocking(False)
            wake_writer.setblocking(False)
            loop = cls(poll_interval, wake_reader, wake_writer)

            def request_stop(_signum: int, _frame: FrameType | None) -> None:
                if loop.stopping:
                    return
                loop._stopping = True
                loop._wake()

            # Python 只允许主线程安装信号处理器；非主线程调用保留原有轮询行为。
            if current_thread() is main_thread():
                for sig in (signal.SIGTERM, signal.SIGINT):
                    previous = signal.signal(sig, request_stop)
                    handlers.callback(signal.signal, sig, previous)
            path = os.getenv("EDUGRADE_WORKER_HEALTH_FILE", "") if health_file is None else health_file
            health = WorkerHealth(path) if path else None
            handlers.callback(active_worker_health.reset, active_worker_health.set(health))
            if health is not None:
                health.reset()
            yield loop

    def _wake(self) -> None:
        # 信号处理器与任务线程共用非阻塞唤醒；缓冲区已满时，主线程已能读到唤醒。
        try:
            self._wake_writer.send(b"\0")
        except BlockingIOError:
            pass

    def wait(self, seconds: float | None) -> None:
        """等待下次尝试，收到停机信号时提前返回。"""
        if not self.stopping and select.select([self._wake_reader], [], [], seconds)[0]:
            self._wake_reader.recv(4096)

    def run(
        self,
        cycle: Callable[[], int | None],
        *,
        on_error: Callable[[Exception], float | None] | None = None,
    ) -> None:
        """每轮返回处理数，返回 None 表示按业务约定退出。

        一轮可以依次检查多个队列，调用方应在各次领取前检查停止状态。
        """
        health = active_worker_health.get()
        while not self.stopping:
            try:
                processed = cycle()
            except Exception as exc:
                if on_error is None:
                    raise
                delay = max(self.poll_interval, on_error(exc) or 0)
            else:
                if processed is None:
                    return
                if health is not None:
                    health.record()
                if processed != 0:
                    continue
                # 空队列时错开副本的下一次领取；失败重试遵循调用方或服务端的等待时间。
                delay = random.uniform(self.poll_interval, self.poll_interval * 1.2)
            if not self.stopping:
                self.wait(delay)

    def run_tasks(
        self,
        claim: Callable[[int], Sequence[_Task]],
        process: Callable[[_Task], None],
        *,
        concurrency: int,
        on_error: Callable[[Exception], float | None] | None = None,
        once: bool = False,
    ) -> int:
        """只领取有执行槽的任务，单次模式处理一批并返回领取数量。"""
        health = active_worker_health.get()
        pending: set[Future[None]] = set()
        claimed = 0
        idle_until = retry_until = 0.0

        def retry_deadline(exc: Exception) -> float:
            if on_error is None:
                raise exc
            return time.monotonic() + max(self.poll_interval, on_error(exc) or 0.0)

        with ThreadPoolExecutor(max_workers=concurrency, thread_name_prefix="edugrade-task") as pool:
            while not self.stopping:
                finished = {future for future in pending if future.done()}
                pending.difference_update(finished)
                for future in finished:
                    try:
                        future.result()
                    except Exception as exc:  # noqa: BLE001 - 单个任务的失败由调用方决定是否继续领取。
                        retry_until = max(retry_until, retry_deadline(exc))
                    else:
                        idle_until = 0.0

                if self.stopping:
                    break
                slots = concurrency - len(pending)
                delay = max(idle_until, retry_until) - time.monotonic()
                if not slots or delay > 0:
                    self.wait(delay if slots else None)
                    continue

                try:
                    tasks = claim(slots)
                except Exception as exc:  # noqa: BLE001 - 领取回调可能抛出不同客户端的协议错误。
                    retry_until = retry_deadline(exc)
                    continue
                if len(tasks) > slots:
                    raise RuntimeError("worker claim exceeded available execution slots")
                if health is not None:
                    health.record()
                # 信号可能在领取请求途中到达；返回的租约已建立，仍须执行并结算。
                for task in tasks:
                    # 每个执行上下文独立，续租线程仍可读到当前进程的健康标记。
                    future = pool.submit(copy_context().run, process, task)
                    pending.add(future)
                    future.add_done_callback(lambda _: self._wake())
                claimed += len(tasks)
                if once:
                    break
                if not tasks:
                    idle_until = time.monotonic() + random.uniform(self.poll_interval, self.poll_interval * 1.2)

            for future in pending:
                try:
                    future.result()
                except Exception as exc:  # noqa: BLE001 - 停机期间仍交给调用方记录在途任务的失败。
                    retry_deadline(exc)
        return claimed

from __future__ import annotations

import signal
from threading import Event

from edugrade_worker_runtime import WorkerLoopRunner
from edugrade_worker_runtime.health import active_worker_health, is_healthy
from page_processing.config import Config
from page_processing.runner import Runner


def test_refills_only_the_free_slot_and_drains_the_claim_active_during_sigterm(monkeypatch, tmp_path) -> None:
    slow_started = Event()
    replacement_started = Event()
    limits = []
    completed = []

    def task(key):
        return {"id": key, "lease_token": f"lease-{key}", "task_type": "capture_file_decode"}

    class Client:
        def claim(self, _worker, limit, _lease_seconds):
            limits.append(limit)
            if len(limits) == 1:
                return [task("fast"), task("slow")]
            assert limits == [2, 1]
            # 网关已开始处理这次领取。即使这时停机，返回的替补任务也需要正常结算。
            signal.raise_signal(signal.SIGTERM)
            return [task("replacement")]

        def heartbeat(self, *_args, **_kwargs):
            pass

    def capture(task_data, lease, _heartbeat):
        key = task_data["id"]
        assert lease.task_id == key
        assert lease.lease_token == f"lease-{key}"
        assert active_worker_health.get() is not None
        if key == "fast":
            assert slow_started.wait(5)
        elif key == "slow":
            slow_started.set()
            assert replacement_started.wait(5)
        else:
            replacement_started.set()
        completed.append(key)

    runner = Runner(Client(), Config("http://api", "demo", "worker", "secret", "worker-1", batch_size=2, concurrency=2))
    monkeypatch.setattr(runner, "_process_capture", capture)
    health_path = str(tmp_path / "worker-healthy")
    with WorkerLoopRunner.handling_signals(60, health_file=health_path) as loop:
        runner.run_forever(loop)
    assert limits == [2, 1]
    assert sorted(completed) == ["fast", "replacement", "slow"]
    assert is_healthy(health_path, 10)

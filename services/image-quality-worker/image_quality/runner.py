from __future__ import annotations

import hashlib
import json
import logging
import time
from collections.abc import Callable
from functools import partial
from typing import Protocol

from edugrade_worker_runtime import LeaseHeartbeat, TaskLeaseContext, WorkerLoopRunner

from image_quality.api import WORKER_SERVICE, APIError
from image_quality.config import EngineConfig
from image_quality.engine import ImageQualityError, analyze_and_normalize

LOGGER = logging.getLogger(__name__)


class ImageQualityClient(Protocol):
    def claim_jobs(self, worker_instance_id: str, limit: int, lease_seconds: int) -> list[dict]:
        ...

    def download(self, url: str, lease: TaskLeaseContext) -> bytes:
        ...

    def heartbeat(self, lease: TaskLeaseContext, lease_seconds: int, timeout: float) -> None:
        ...

    def request_normalized_asset(self, run_id: str, lease: TaskLeaseContext, payload: dict) -> dict:
        ...

    def upload_normalized(self, slot: dict, job: dict, lease: TaskLeaseContext, normalized_png: bytes, sha256: str) -> str:
        ...

    def submit_result(self, run_id: str, lease: TaskLeaseContext, payload: dict) -> None:
        ...

    def submit_failure(self, run_id: str, lease: TaskLeaseContext, payload: dict) -> None:
        ...


class ImageQualityRunner:
    def __init__(self, client: ImageQualityClient, config: EngineConfig) -> None:
        self.client = client
        self.config = config

    def run_once(self) -> int:
        with WorkerLoopRunner.handling_signals(self.config.poll_interval) as loop:
            return self.run(loop, once=True)

    def run(
        self,
        loop: WorkerLoopRunner,
        *,
        before_claim: Callable[[], None] | None = None,
        on_error: Callable[[Exception], float | None] | None = None,
        once: bool = False,
    ) -> int:
        def claim(slots: int) -> list[dict]:
            if before_claim is not None:
                before_claim()
            if loop.stopping:
                return []
            return self.client.claim_jobs(
                self.config.worker_instance_id.strip(), min(slots, self.config.batch_size), self.config.lease_seconds,
            )

        return loop.run_tasks(claim, self._run_job, concurrency=self.config.concurrency, on_error=on_error, once=once)

    def _run_job(self, job: dict) -> None:
        worker_id = self.config.worker_instance_id.strip()
        lease_seconds = self.config.lease_seconds
        heartbeat_timeout = self.config.heartbeat_timeout
        task_id = str(job.get("runtime_task_id") or "").strip()
        lease_token = str(job.get("lease_token") or "").strip()
        if not task_id or not lease_token or not worker_id:
            raise APIError("image quality job is missing its task capability")
        # 文件、心跳和结果共享该次认领的身份，晚到的心跳仍使用原任务的租约。
        lease = TaskLeaseContext(task_id, lease_token, WORKER_SERVICE, worker_id, trace_id=job.get("trace_id"))
        try:
            with LeaseHeartbeat(
                send=partial(self.client.heartbeat, lease, lease_seconds, heartbeat_timeout),
                interval=self.config.heartbeat_interval,
                lease_seconds=lease_seconds,
                request_timeout=heartbeat_timeout,
                thread_name=f"image-quality-heartbeat-{worker_id}",
            ) as heartbeat:
                self._process_job(job, lease, heartbeat)
        except Exception as exc:  # noqa: BLE001 - 任务边界必须报告解码器或客户端的任何失败。
            self._fail_job(job, lease, exc)

    def run_forever(self) -> None:
        with WorkerLoopRunner.handling_signals(self.config.poll_interval) as loop:
            self.run(loop)

    def _process_job(self, job: dict, lease: TaskLeaseContext, heartbeat: LeaseHeartbeat) -> None:
        started = time.perf_counter()
        image_bytes = self.client.download(str(job["download_url"]), lease)
        heartbeat.raise_if_failed()
        result = analyze_and_normalize(image_bytes)
        heartbeat.raise_if_failed()
        png_hash = hashlib.sha256(result.normalized_png).hexdigest()
        slot = self.client.request_normalized_asset(
            str(job["run_id"]),
            lease,
            {
                "content_type": "image/png",
                "byte_size": len(result.normalized_png),
                "sha256": png_hash,
                "pixel_width": result.quality_report["pixel_width"],
                "pixel_height": result.quality_report["pixel_height"],
            },
        )
        # 先完成标准化文件上传再提交结果，文件哈希与结果版本共同绑定这次处理内容。
        normalized_file_asset_id = self.client.upload_normalized(slot, job, lease, result.normalized_png, png_hash)
        heartbeat.raise_if_failed()
        payload = {
            "attempt_no": job["attempt_no"],
            "result_version": _result_version(result.quality_status, png_hash, result.quality_report, result.quality_issues),
            "duration_ms": int((time.perf_counter() - started) * 1000),
            "processing_status": "completed",
            "quality_status": result.quality_status,
            "normalized_file_asset_id": normalized_file_asset_id,
            "quality_report": result.quality_report,
            "quality_issues": result.quality_issues,
            "normalization_transform": result.normalization_transform,
        }
        heartbeat.stop(raise_on_error=False)
        self.client.submit_result(str(job["run_id"]), lease, payload)
        LOGGER.info("image quality result submitted", extra={
            "task_id": lease.task_id, "trace_id": lease.trace_id, "duration_ms": payload["duration_ms"],
        })

    def _fail_job(self, job: dict, lease: TaskLeaseContext, exc: Exception) -> None:
        error_code = "image_quality_processing_failed"
        processing_status = "terminal_error" if isinstance(exc, ImageQualityError) else "retryable_error"
        error_detail = {"phase": "process", "error_type": type(exc).__name__}
        LOGGER.warning("image quality task failed", extra={
            "task_id": lease.task_id, "trace_id": lease.trace_id, "error_code": error_code,
            "error_type": error_detail["error_type"],
        })
        result_version = "sha256:" + hashlib.sha256(
            json.dumps({"error_code": error_code, "attempt_no": job["attempt_no"]}, sort_keys=True).encode("utf-8")
        ).hexdigest()
        self.client.submit_failure(
            str(job["run_id"]),
            lease,
            {
                "attempt_no": job["attempt_no"],
                "result_version": result_version,
                "duration_ms": 0,
                "processing_status": processing_status,
                "quality_status": "",
                "normalized_file_asset_id": "",
                "quality_report": {},
                "quality_issues": [],
                "normalization_transform": {},
                "error_code": error_code,
                "error_detail": error_detail,
            },
        )


def _result_version(status: str, png_hash: str, report: dict, issues: list[dict]) -> str:
    raw = json.dumps({"status": status, "png_hash": png_hash, "report": report, "issues": issues}, sort_keys=True).encode("utf-8")
    return "sha256:" + hashlib.sha256(raw).hexdigest()

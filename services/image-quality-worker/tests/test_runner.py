from __future__ import annotations

import io
import json
from threading import Barrier

from edugrade_worker_runtime import TaskLeaseContext
from image_quality.config import EngineConfig
from image_quality.runner import ImageQualityRunner
from PIL import Image, ImageDraw

LEASE = TaskLeaseContext("runtime-task-1", "lease-token-1", "image-quality-worker", "worker-a", trace_id="d" * 32)


def test_runner_claims_downloads_processes_uploads_and_submits() -> None:
    client = FakeClient(clear_png())
    runner = ImageQualityRunner(
        client,
        EngineConfig(batch_size=1, lease_seconds=300, worker_instance_id="worker-a"),
    )

    processed = runner.run_once()

    assert processed == 1
    assert client.heartbeats >= 1
    assert client.upload_requested
    assert client.result_submitted is not None
    assert client.result_submitted["quality_status"] == "passed"
    assert client.result_submitted["normalized_file_asset_id"] == "file-normalized-1"
    assert (
        "source_to_normalized_matrix"
        in client.result_submitted["normalization_transform"]
    )
    assert client.requested_dimensions == client.uploaded_dimensions
    assert "student_id" not in json.dumps(client.result_submitted)
    assert "candidate_no" not in json.dumps(client.result_submitted)


def test_runner_reports_terminal_failure_for_unreadable_image() -> None:
    client = FakeClient(b"not-an-image")
    runner = ImageQualityRunner(
        client,
        EngineConfig(batch_size=1, lease_seconds=300, worker_instance_id="worker-a"),
    )

    processed = runner.run_once()

    assert processed == 1
    assert client.failure_submitted is not None
    assert client.failure_submitted["processing_status"] == "terminal_error"
    assert client.failure_submitted["error_code"] == "image_quality_processing_failed"


def test_parallel_quality_jobs_preserve_their_own_results_and_lease() -> None:
    ready = Barrier(2)
    settled = {}
    job_ids = ("first", "second")
    expected_sizes = {"first": (100, 140), "second": (120, 160)}

    class Client:
        def claim_jobs(self, _worker, limit, _lease_seconds):
            assert limit == 2
            return [
                {"runtime_task_id": key, "run_id": key, "lease_token": f"lease-{key}", "download_url": key, "attempt_no": 1}
                for key in job_ids
            ]

        def heartbeat(self, lease, *_args):
            assert lease.lease_token == f"lease-{lease.task_id}"

        def download(self, url, lease):
            assert url == lease.task_id
            # 两份输入必须同时在途，串行执行会让屏障失败。
            ready.wait(timeout=5)
            with Image.new("RGB", expected_sizes[url], "white") as image, io.BytesIO() as output:
                image.save(output, format="PNG")
                return output.getvalue()

        def request_normalized_asset(self, run_id, lease, _payload):
            assert run_id == lease.task_id
            return {"id": run_id}

        def upload_normalized(self, slot, _job, lease, normalized_png, _sha256):
            with Image.open(io.BytesIO(normalized_png)) as image:
                assert image.size == expected_sizes[lease.task_id]
            return slot["id"]

        def submit_result(self, run_id, lease, payload):
            assert payload["normalized_file_asset_id"] == lease.task_id == run_id
            settled[run_id] = payload["processing_status"]

        def submit_failure(self, run_id, _lease, payload):
            settled[run_id] = payload["processing_status"]

    runner = ImageQualityRunner(Client(), EngineConfig(batch_size=2, concurrency=2))
    assert runner.run_once() == 2
    assert settled == dict.fromkeys(job_ids, "completed")


class FakeClient:
    def __init__(self, image_bytes: bytes) -> None:
        self.image_bytes = image_bytes
        self.upload_requested = False
        self.requested_dimensions: tuple[int, int] | None = None
        self.uploaded_dimensions: tuple[int, int] | None = None
        self.result_submitted: dict | None = None
        self.failure_submitted: dict | None = None
        self.heartbeats = 0

    def claim_jobs(
        self, worker_instance_id: str, limit: int, lease_seconds: int
    ) -> list[dict]:
        assert worker_instance_id == "worker-a"
        assert limit == 1
        assert lease_seconds == 300
        return [
            {
                "run_id": "quality-run-1",
                "runtime_task_id": "runtime-task-1",
                "submission_id": "submission-1",
                "exam_id": "exam-1",
                "submission_page_id": "page-1",
                "source_file_asset_id": "file-original-1",
                "source_sha256": "source-hash-1",
                "download_url": "/api/v1/files/file-original-1/download",
                "lease_token": "lease-token-1",
                "trace_id": LEASE.trace_id,
                "attempt_no": 1,
                "profile": {
                    "name": "opencv-default",
                    "version": "v2",
                    "config_hash": "sha256:opencv-default-v2-local-focus-hard-gates",
                },
            }
        ]

    def download(self, url: str, lease: TaskLeaseContext) -> bytes:
        assert url == "/api/v1/files/file-original-1/download"
        assert lease == LEASE
        return self.image_bytes

    def heartbeat(self, lease: TaskLeaseContext, lease_seconds: int, timeout: float) -> None:
        assert lease == LEASE
        assert lease_seconds == 300
        assert timeout == 3
        self.heartbeats += 1

    def request_normalized_asset(self, run_id: str, lease: TaskLeaseContext, payload: dict) -> dict:
        assert run_id == "quality-run-1"
        assert lease == LEASE
        assert payload["content_type"] == "image/png"
        assert payload["sha256"]
        self.requested_dimensions = (payload["pixel_width"], payload["pixel_height"])
        return {
            "upload_url": "/api/v1/files",
            "upload_method": "POST",
            "expected_sha256": payload["sha256"],
        }

    def upload_normalized(
        self, slot: dict, job: dict, lease: TaskLeaseContext, normalized_png: bytes, sha256: str
    ) -> str:
        assert lease == LEASE
        assert slot["expected_sha256"] == sha256
        assert normalized_png.startswith(b"\x89PNG")
        with Image.open(io.BytesIO(normalized_png)) as normalized:
            self.uploaded_dimensions = normalized.size
        self.upload_requested = True
        return "file-normalized-1"

    def submit_result(self, run_id: str, lease: TaskLeaseContext, payload: dict) -> None:
        assert run_id == "quality-run-1"
        assert lease == LEASE
        self.result_submitted = payload

    def submit_failure(self, run_id: str, lease: TaskLeaseContext, payload: dict) -> None:
        assert run_id == "quality-run-1"
        assert lease == LEASE
        self.failure_submitted = payload


def clear_png() -> bytes:
    image = Image.new("RGB", (1800, 2400), "white")
    draw = ImageDraw.Draw(image)
    draw.rectangle((75, 75, 1725, 2325), outline="black", width=12)
    for y in range(250, 2150, 175):
        draw.line((200, y, 1600, y), fill="black", width=10)
    output = io.BytesIO()
    image.save(output, format="PNG")
    return output.getvalue()

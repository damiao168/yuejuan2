from __future__ import annotations

from contextlib import nullcontext
from pathlib import Path

from edugrade_worker_runtime import TaskLeaseContext
from page_processing.config import Config
from page_processing.runner import Runner
from PIL import Image

LEASE = TaskLeaseContext("task-1", "lease-1", "page-processing", "worker-1")


class FakeClient:
    def __init__(self, image: Path) -> None:
        self.image = image
        self.completed = None
        self.uploads = []

    def download_to_tempfile(self, path: str, *, lease: TaskLeaseContext) -> nullcontext[Path]:
        return nullcontext(self.image)

    def upload_asset(self, task: dict, owner_type: str, owner_id: str, filename: str, data: bytes, *, lease: TaskLeaseContext) -> dict:
        self.uploads.append((owner_type, owner_id, filename))
        return {"id": f"asset-{len(self.uploads)}", "hash_sha256": f"hash-{len(self.uploads)}"}

    def complete_paper_import_decode(self, import_id: str, payload: dict, *, lease: TaskLeaseContext) -> None:
        self.completed = (import_id, payload)


def test_layout_task_renders_paper_import_for_existing_ocr_worker(tmp_path: Path) -> None:
    path = tmp_path / "page"
    with Image.new("RGB", (320, 200), "white") as image:
        image.save(path, "PNG")
    client = FakeClient(path)
    runner = Runner(client, Config("http://api", "demo", "worker", "secret", "worker-1"))
    runner._process_paper_import_decode({
        "id": "task-1", "lease_token": "lease-1", "source_type": "paper_import_job",
        "payload": {"paper_import_id": "import-1", "exam_id": "exam-1", "documents": [
            {"source_id": "source-1", "document_index": 0, "role_hint": "auto", "download_url": "/files/paper", "content_type": "image/png", "max_pages": 10},
        ]},
    }, LEASE)
    assert client.completed is not None
    import_id, result = client.completed
    assert import_id == "import-1"
    assert result["pages"][0]["source_id"] == "source-1"
    assert result["pages"][0]["document_index"] == 0
    assert client.uploads[0][0:2] == ("import", "import-1")

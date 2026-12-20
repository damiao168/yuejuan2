import pytest
from ocr_worker.api import EduGradeClient


@pytest.mark.parametrize(
    ("method", "args", "queue", "limit"),
    [
        ("claim_tasks", ("worker-33", 3, 17), "ocr", 3),
        ("claim_math_tasks", ("worker-33", 17), "math-understanding", 1),
        ("claim_paper_formula_tasks", ("worker-33", 17), "paper-formula", 1),
        ("claim_math_verification_tasks", ("worker-33", 17), "math-verification", 1),
    ],
)
def test_claim_entry_keeps_path_payload_and_worker_identity(monkeypatch, method, args, queue, limit):
    client = EduGradeClient("http://api.invalid", "demo", "worker", "test-only")
    tasks = [{"id": "task-33"}]
    calls = []

    def request(verb, path, payload, *, claim_key):
        calls.append((verb, path, payload, claim_key))
        return {"tasks": tasks}

    monkeypatch.setattr(client, "_request", request)

    assert getattr(client, method)(*args) is tasks
    assert calls == [("POST", "/api/v1/internal/worker/tasks/claim", {
        "queue_name": queue,
        "worker_service": "ocr-worker",
        "worker_instance_id": "worker-33",
        "limit": limit,
        "lease_seconds": 17,
    }, "tasks")]


@pytest.mark.parametrize("response", [{}, {"tasks": None}, {"tasks": "not-a-list"}])
def test_claim_nonlist_response_still_returns_empty_list(monkeypatch, response):
    client = EduGradeClient("http://api.invalid", "demo", "worker", "test-only")
    monkeypatch.setattr(client, "_request", lambda *_args, **_kwargs: response)

    assert client.claim_tasks("worker-33", 3, 17) == []

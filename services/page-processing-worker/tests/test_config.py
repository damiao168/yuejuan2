from __future__ import annotations

import pytest
from page_processing.config import Config, load_config


def test_api_password_loads_from_a_file(monkeypatch, tmp_path) -> None:
    password_file = tmp_path / "processing-password"
    password_file.write_bytes(b"processing-file-password\n")
    monkeypatch.setenv("EDUGRADE_PAGE_PROCESSING_PASSWORD", "")
    monkeypatch.setenv("EDUGRADE_PAGE_PROCESSING_PASSWORD_FILE", str(password_file))

    assert load_config().password == "processing-file-password"


def config(**overrides: object) -> Config:
    values = {
        "base_url": "http://api",
        "tenant_code": "demo",
        "username": "worker",
        "password": "secret",
        "worker_id": "worker-1",
    }
    values.update(overrides)
    return Config(**values)


def test_sequential_worker_rejects_claiming_multiple_tasks() -> None:
    with pytest.raises(ValueError, match="batch_size must be 1"):
        config(batch_size=2)


def test_minimal_environment_uses_valid_sequential_batch_size(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("EDUGRADE_PAGE_PROCESSING_BATCH_SIZE", raising=False)
    monkeypatch.delenv("EDUGRADE_PAGE_PROCESSING_CONCURRENCY", raising=False)

    loaded = load_config()

    assert loaded.batch_size == 1
    assert loaded.concurrency == 1


def test_concurrency_sets_batch_size_default_but_rejects_excess_slots(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("EDUGRADE_PAGE_PROCESSING_BATCH_SIZE", raising=False)
    monkeypatch.setenv("EDUGRADE_PAGE_PROCESSING_CONCURRENCY", "2")

    assert load_config().batch_size == 2
    with pytest.raises(ValueError, match="concurrency must be between 1 and 2"):
        config(concurrency=3)


@pytest.mark.parametrize("poll_interval", [0, -1, float("nan")])
def test_poll_interval_must_be_finite_and_positive(poll_interval: float) -> None:
    with pytest.raises(ValueError, match="poll_interval"):
        config(poll_interval=poll_interval)

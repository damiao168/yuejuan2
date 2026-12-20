from __future__ import annotations

import pytest
from image_quality.config import (
    APIConfig,
    EngineConfig,
    load_api_config,
    load_engine_config,
)


def test_api_password_loads_from_a_file(monkeypatch, tmp_path) -> None:
    password_file = tmp_path / "quality-password"
    password_file.write_bytes(b"quality-file-password\r\n")
    monkeypatch.setenv("EDUGRADE_IMAGE_QUALITY_USERNAME", "quality-worker")
    monkeypatch.delenv("EDUGRADE_IMAGE_QUALITY_PASSWORD", raising=False)
    monkeypatch.setenv("EDUGRADE_IMAGE_QUALITY_PASSWORD_FILE", str(password_file))

    assert load_api_config().password == "quality-file-password"


def test_default_batch_size_matches_sequential_worker(monkeypatch) -> None:
    monkeypatch.delenv("EDUGRADE_IMAGE_QUALITY_BATCH_SIZE", raising=False)
    monkeypatch.delenv("EDUGRADE_IMAGE_QUALITY_CONCURRENCY", raising=False)

    assert load_engine_config().batch_size == 1
    assert load_engine_config().concurrency == 1


def test_concurrency_sets_batch_size_default_but_rejects_excess_slots(monkeypatch) -> None:
    monkeypatch.delenv("EDUGRADE_IMAGE_QUALITY_BATCH_SIZE", raising=False)
    monkeypatch.setenv("EDUGRADE_IMAGE_QUALITY_CONCURRENCY", "2")

    assert load_engine_config().batch_size == 2
    with pytest.raises(ValueError, match="CONCURRENCY must be between 1 and 2"):
        EngineConfig(concurrency=3)


def test_sequential_worker_rejects_claiming_multiple_jobs() -> None:
    with pytest.raises(ValueError, match="must be 1"):
        EngineConfig(batch_size=2)


def test_heartbeat_window_must_fit_inside_lease() -> None:
    with pytest.raises(ValueError, match="heartbeat"):
        EngineConfig(lease_seconds=30, heartbeat_interval=29, heartbeat_timeout=2)


@pytest.mark.parametrize("poll_interval", [0, -1, float("nan")])
def test_poll_interval_must_be_finite_and_positive(poll_interval: float) -> None:
    with pytest.raises(ValueError, match="POLL_INTERVAL"):
        EngineConfig(poll_interval=poll_interval)


def test_api_credentials_are_required_at_startup() -> None:
    with pytest.raises(ValueError, match="USERNAME"):
        APIConfig("http://api", "demo", "", "secret")

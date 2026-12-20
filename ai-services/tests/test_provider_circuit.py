from concurrent.futures import ThreadPoolExecutor
from unittest.mock import patch

import pytest
from grading_agent.errors import CIRCUIT_OPEN, AgentError
from grading_agent.execution_diagnostics import (
    merge_attempt_diagnostics,
    terminal_execution_error,
)
from grading_agent.managed_model import create_managed_model
from grading_agent.provider_circuit import (
    COOLDOWN_SECONDS,
    FAILURE_THRESHOLD,
    STATE_RETENTION_SECONDS,
    ProviderCircuit,
    provider_key,
    record_response_status,
)
from helpers import settings


def test_recovery_probe_excludes_concurrent_and_late_requests():
    now = 0
    circuit = ProviderCircuit(now=lambda: now, limit=3)
    key = provider_key("PROVIDER", "https://MODELS.example.test:443/v1/", "Model")
    same_key = provider_key("provider", "https://models.example.test/v1", "Model")
    assert same_key == key

    # 先发出的请求在熔断后才返回，不能缩短冷却或重复打开。
    with circuit.generation(key, "late", {}):
        for status in (429, 503, 200, 503, 401, 503, 503):
            with circuit.generation(key, "generation", {}):
                record_response_status(status)
        record_response_status(200)
    assert "edugrade_model_provider_circuit_opened_total 1\n" in circuit.metrics()
    with pytest.raises(AgentError, match="temporarily unavailable") as blocked, circuit.generation(same_key, "blocked", {}):
        pytest.fail("cooldown admitted a generation")
    assert blocked.value.code == CIRCUIT_OPEN
    assert not blocked.value.retryable

    distinct = provider_key("provider", "https://models.example.test/v1", "model")
    with circuit.generation(distinct, "other-model", {}):
        record_response_status(200)

    def competing_request(_index):
        with pytest.raises(AgentError) as caught, circuit.generation(key, "competitor", {}):
            pytest.fail("a second recovery probe was admitted")
        return caught.value.code

    now += COOLDOWN_SECONDS
    with pytest.raises(ConnectionAbortedError), circuit.generation(key, "cancelled-probe", {}):
        with ThreadPoolExecutor(max_workers=4) as workers:
            assert list(workers.map(competing_request, range(16))) == [CIRCUIT_OPEN] * 16
        raise ConnectionAbortedError
    with circuit.generation(key, "failed-probe", {}):
        record_response_status(503)
    assert "edugrade_model_provider_circuit_opened_total 2\n" in circuit.metrics()
    now += STATE_RETENTION_SECONDS
    with circuit.generation(key, "successful-probe", {}):
        assert competing_request(0) == CIRCUIT_OPEN
        record_response_status(200)
    with circuit.generation(key, "resumed", {}):
        record_response_status(503)
    assert "edugrade_model_provider_circuits_open 0\n" in circuit.metrics()


def test_capacity_keeps_other_models_available_and_reclaims_idle_slots():
    now = 0
    circuit = ProviderCircuit(now=lambda: now, limit=1)
    first = provider_key("provider", "https://models.example.test/v1", "first")
    second = provider_key("provider", "https://models.example.test/v1", "second")
    with circuit.generation(first, "first-call", {}):
        record_response_status(503)
    with circuit.generation(second, "capacity-exhausted", {}):
        record_response_status(503)
    assert "edugrade_model_provider_circuit_untracked_total 1\n" in circuit.metrics()
    now += STATE_RETENTION_SECONDS
    for _ in range(FAILURE_THRESHOLD):
        with circuit.generation(second, "reclaimed", {}):
            record_response_status(503)
    assert "edugrade_model_provider_circuits_open 1\n" in circuit.metrics()


def test_rejected_comparison_preserves_reported_observation_usage():
    observed = {"finish_outcome": "completed", "provider_request_count": 1, "usage_status": "reported",
                "usage": {"input_tokens": 4, "output_tokens": 2, "total_tokens": 6}}
    rejected = {"finish_outcome": "unavailable", "provider_request_count": 0, "usage_status": "unavailable"}
    facts = merge_attempt_diagnostics(observed, rejected, attempts=2)
    assert facts["provider_request_count"] == 1
    assert facts["usage_status"] == "reported"
    assert facts["usage"] == observed["usage"]
    error = AgentError(CIRCUIT_OPEN, "temporarily unavailable", status=503, execution_diagnostics=facts)
    assert terminal_execution_error(error)


@pytest.mark.parametrize("adapter,host", [
    ("openai_compatible", "models.example.test/v1"), ("dashscope_native", "dashscope.aliyuncs.com/api/v1"),
])
def test_managed_adapter_instances_share_circuit_without_counting_rejected_generation(adapter, host):
    circuit = ProviderCircuit()
    config = {"adapter_type": adapter, "provider_key": "fixture", "base_url": f"https://{host}",
              "api_key": "synthetic-only-secret", "model_name": "shared-model", "model_version": "v1"}
    with (patch("grading_agent.model.generation_circuit", circuit),
          patch("grading_agent.managed_model.public_json_transport") as send):
        send.side_effect = AgentError("model_request_rejected", "provider returned HTTP 503", status=502,
                                      upstream_http_status=503)
        for _ in range(FAILURE_THRESHOLD):
            model = create_managed_model(settings(), config)
            with pytest.raises(AgentError) as failure:
                model.request_structured("provider-failure", [], {"type": "object"}, "paper")
            assert failure.value.upstream_http_status == 503
        new_revision = dict(config, api_key="rotated-synthetic-secret", model_version="v2")
        model = create_managed_model(settings(), new_revision)
        with pytest.raises(AgentError) as blocked:
            model.request_structured("never-dispatched", [], {"type": "object"}, "paper")
        assert blocked.value.code == CIRCUIT_OPEN
        assert blocked.value.status == 503
        assert blocked.value.execution_diagnostics["provider_request_count"] == 0
        assert send.call_count == FAILURE_THRESHOLD
        assert "shared-model" not in circuit.metrics()
        assert host not in circuit.metrics()

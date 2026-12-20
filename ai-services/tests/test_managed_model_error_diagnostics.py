import json
from unittest.mock import patch

import anyio
import httpcore
import pytest
from grading_agent.errors import CIRCUIT_OPEN, SAFE_UPSTREAM_ERROR_CODES, AgentError
from grading_agent.managed_model import (
    MAX_PROVIDER_ERROR_BYTES,
    public_json_transport,
    public_model_ready,
)
from grading_agent.provider_adapter import build_provider_adapter
from grading_agent.provider_circuit import FAILURE_THRESHOLD, ProviderCircuit
from helpers import settings
from provider_stream import provider_stream, request_body


def transport_error(status, body=None, read_error=None):
    with provider_stream(status, body, read_error=read_error) as stream, pytest.raises(AgentError) as caught:
        public_json_transport("https://example.test/v1", {}, {}, 1)
    assert request_body(stream) == b"{}"
    assert stream.read.await_count == (2 if read_error or len(body) > MAX_PROVIDER_ERROR_BYTES else 3)
    return caught.value


@pytest.mark.parametrize("provider_code", sorted(SAFE_UPSTREAM_ERROR_CODES))
def test_provider_diagnostics_only_preserve_allowlisted_error_codes(provider_code):
    body = json.dumps({"error": {"code": provider_code, "message": "private-key-and-student-content"}}).encode()
    error = transport_error(400, body)
    assert error.code == "model_request_rejected"
    assert error.message == "provider returned HTTP 400"
    assert error.upstream_diagnostics() == {"upstream_http_status": 400, "upstream_error_code": provider_code}
    assert "private-key-and-student-content" not in json.dumps(error.payload())
    assert "upstream_http_status" not in error.payload()["error"]


@pytest.mark.parametrize("status, code", [(401, "model_auth_failed"), (403, "model_auth_failed"),
                                        (429, "model_rate_limited"), (503, "model_request_rejected")])
def test_http_diagnostics_do_not_change_existing_model_error_classification(status, code):
    error = transport_error(status, b'{"error":{"code":"unknown-private-provider-code"}}')
    assert error.code == code
    assert error.status == 502
    assert error.upstream_diagnostics() == {"upstream_http_status": status}
    assert "unknown-private-provider-code" not in str(error)


@pytest.mark.parametrize("provider_code", ["private-key-and-student-content", "invalid_parameter: private-key",
                                           {"echo": "private-key"}, ["invalid_api_key"], 42, None])
def test_provider_error_code_echo_or_wrong_type_is_discarded(provider_code):
    body = json.dumps({"error": {"code": provider_code, "message": "private-key-and-student-content"}}).encode()
    error = transport_error(422, body)
    assert error.upstream_diagnostics() == {"upstream_http_status": 422}
    assert "private-key" not in json.dumps(error.payload())


@pytest.mark.parametrize("body", [b"not-json-private-key", b"\xff", b"[]", b'{"error":"private-key"}',
                                 b'{"error":{"code":"invalid_api_key"},"echo":"' + b"x" * MAX_PROVIDER_ERROR_BYTES])
def test_invalid_or_oversized_provider_error_keeps_http_status_without_raw_body(body):
    error = transport_error(400, body)
    assert error.upstream_diagnostics() == {"upstream_http_status": 400}
    assert error.message == "provider returned HTTP 400"


def test_deeply_nested_provider_error_keeps_original_http_error_without_body_echo():
    body = b"[" * 2000 + b'"private-provider-body"' + b"]" * 2000
    assert len(body) < MAX_PROVIDER_ERROR_BYTES
    error = transport_error(404, body)
    assert error.code == "model_request_rejected"
    assert error.upstream_diagnostics() == {"upstream_http_status": 404}
    assert error.message == "provider returned HTTP 404"
    assert "private-provider-body" not in json.dumps(error.payload())


@pytest.mark.parametrize("read_error", [OSError("private-read-error"), httpcore.RemoteProtocolError("private-body"),
                                        httpcore.ReadTimeout("private-timeout")])
def test_provider_error_read_failure_does_not_replace_original_http_status(read_error):
    error = transport_error(400, read_error=read_error)
    assert error.upstream_diagnostics() == {"upstream_http_status": 400}
    assert "private" not in json.dumps(error.payload())


def test_successful_http_response_with_incomplete_body_is_a_safe_transport_failure():
    headers = b"Content-Type: application/json\r\nContent-Length: 100\r\n"
    with provider_stream(200, b"private-student-body", headers=headers) as stream, pytest.raises(AgentError) as caught:
        public_json_transport("https://private-provider.example.test/v1", {}, {"Authorization": "Bearer private-key"}, 1)
    error = caught.value
    assert error.code == "model_unavailable"
    assert error.status == 503
    assert error.retryable is True
    assert error.upstream_diagnostics() == {}
    assert "private" not in json.dumps(error.payload())
    assert "private" not in str(error)
    assert request_body(stream) == b"{}"
    assert stream.read.await_count == 3


@pytest.mark.parametrize("headers", [b"", b"Content-Type: text/html\r\n",
                                     b"Content-Type: application/json\r\nContent-Length: 4000001\r\n"])
def test_invalid_media_and_oversized_length_never_read_the_response_body(headers):
    with provider_stream(headers=headers) as stream, pytest.raises(AgentError) as caught:
        public_json_transport("https://example.test/v1", {}, {}, 2)
    assert caught.value.code == "model_output_invalid"
    stream.read.assert_awaited_once()


def test_streamed_json_limit_checks_actual_bytes_including_chunked_bodies():
    headers = b"Content-Type: application/vendor+json; charset=utf-8\r\nTransfer-Encoding: chunked\r\n"
    with patch("grading_agent.managed_model.MAX_PROVIDER_JSON_BYTES", 2):
        with provider_stream(body=b"1\r\n{\r\n1\r\n}\r\n0\r\n\r\n", headers=headers):
            assert public_json_transport("https://example.test/v1", {}, {}, 2) == {}
        with provider_stream(body=b"2\r\n{}\r\n1\r\n \r\n", headers=headers) as stream, pytest.raises(AgentError) as caught:
            public_json_transport("https://example.test/v1", {}, {}, 2)
        assert caught.value.code == "model_output_invalid"
        assert stream.read.await_count == 2


@pytest.mark.parametrize("status", [200, 429])
def test_response_deadline_stops_slow_streams_and_keeps_known_http_errors(status):
    # 响应头已收到，后续每块都很快，但完整响应超过总预算。
    with provider_stream() as stream:
        async def slow_read(*args, **kwargs):
            if stream.read.await_count == 1:
                return f"HTTP/1.1 {status} Synthetic\r\nContent-Type: application/json\r\n\r\n".encode()
            await anyio.sleep(0.05)
            return b" " if stream.read.await_count < 30 else b""

        stream.read.side_effect = slow_read
        if status == 200:
            with pytest.raises(TimeoutError):
                public_json_transport("https://example.test/v1", {}, {}, 0.4)
        else:
            with pytest.raises(AgentError) as caught:
                public_json_transport("https://example.test/v1", {}, {}, 0.4)
            assert caught.value.upstream_diagnostics() == {"upstream_http_status": 429}
        assert 1 < stream.read.await_count < 30


def test_generation_circuit_survives_async_boundary_and_does_not_count_readiness():
    adapter = build_provider_adapter(settings())
    with patch("grading_agent.model.generation_circuit", ProviderCircuit()):
        for _ in range(FAILURE_THRESHOLD):
            with provider_stream(503), pytest.raises(AgentError) as failure:
                adapter.request_structured("fixture", [], {"type": "object"}, "example")
            assert failure.value.retryable
            assert adapter.last_execution_diagnostics()["provider_request_count"] == 1
            with provider_stream() as stream:
                assert adapter.ready()
                stream.read.assert_awaited_once()
        with patch("anyio.getaddrinfo") as dns, pytest.raises(AgentError) as blocked:
            adapter.request_structured("blocked", [], {"type": "object"}, "example")
        assert blocked.value.code == CIRCUIT_OPEN
        assert adapter.last_execution_diagnostics()["provider_request_count"] == 0
        dns.assert_not_awaited()


def test_dns_timeout_and_empty_answers_fail_readiness_before_connecting():
    with patch("httpcore.AnyIOBackend.connect_tcp") as connect:
        with patch("anyio.getaddrinfo", return_value=[]):
            assert not public_model_ready("https://example.test/v1", "synthetic", 1)
        with patch("anyio.getaddrinfo", side_effect=TimeoutError):
            assert not public_model_ready("https://example.test/v1", "synthetic", 1)
        connect.assert_not_awaited()


@pytest.mark.parametrize("status", [99, 600, True, "400", None])
def test_agent_error_rejects_untrusted_upstream_status_values(status):
    error = AgentError("model_request_rejected", "request failed", upstream_http_status=status,
                       upstream_error_code="echo-private-key")
    assert error.upstream_diagnostics() == {}

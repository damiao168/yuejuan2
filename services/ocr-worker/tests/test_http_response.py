from __future__ import annotations

from http.client import HTTPResponse
from io import BytesIO
from types import SimpleNamespace

import pytest
from edugrade_worker_runtime import (
    ResponseTooLarge,
    ResponseValidationError,
    UnexpectedContentType,
    read_bounded,
    read_file_response,
    read_json_response,
    validate_service_url,
)


class Response:
    def __init__(self, body: bytes, headers: dict[str, str] | None = None) -> None:
        self.body = BytesIO(body)
        self.headers = headers or {}

    def read(self, amount: int = -1) -> bytes:
        return self.body.read(amount)


ABC_DIGEST = "sha-256=:ungWv48Bz+pBQUDeXa4iI7ADYaOWF3qctBD/YfIAFa0=:"


@pytest.mark.parametrize("digest", [{}, {"Content-Digest": ABC_DIGEST}])
def test_file_response_matches_length_and_accepts_legacy_gateway(digest: dict[str, str]) -> None:
    response = Response(b"abc", {"Content-Length": "3", **digest})
    assert read_file_response(response, 3) == b"abc"


@pytest.mark.parametrize(("body", "digest"), [(b"abd", ABC_DIGEST), (b"abc", "invalid"), (b"abc", "")])
def test_file_response_rejects_corruption_and_invalid_digest(body: bytes, digest: str) -> None:
    response = Response(body, {"Content-Length": "3", "Content-Digest": digest})
    with pytest.raises(ResponseValidationError, match="SHA-256"):
        read_file_response(response, 3)


def test_file_response_rejects_conflicting_digest_fields() -> None:
    wire = f"HTTP/1.1 200 OK\r\nContent-Length: 3\r\nContent-Digest: {ABC_DIGEST}\r\nContent-Digest: invalid\r\n\r\nabc"
    response = HTTPResponse(SimpleNamespace(makefile=lambda _mode: BytesIO(wire.encode())))
    with response:
        response.begin()
        with pytest.raises(ResponseValidationError, match="SHA-256"):
            read_file_response(response, 3)


@pytest.mark.parametrize("wire", [
    b"Content-Length: 4\r\n\r\nabc",
    b"Transfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n",
])
def test_truncated_file_responses_are_transport_failures(wire: bytes) -> None:
    # 标准库对固定长度截断可能只返回部分字节，对分块截断会抛 IncompleteRead。
    response = HTTPResponse(SimpleNamespace(makefile=lambda _mode: BytesIO(b"HTTP/1.1 200 OK\r\n" + wire)))
    with response:
        response.begin()
        with pytest.raises(ConnectionError, match="file response ended before"):
            read_file_response(response, 10)


def test_file_response_preserves_size_limit_before_read() -> None:
    response = Response(b"abc", {"Content-Length": "3", "Content-Digest": ABC_DIGEST})
    with pytest.raises(ResponseTooLarge):
        read_file_response(response, 2)
    assert response.body.tell() == 0


def test_content_length_over_limit_is_rejected_before_read() -> None:
    response = Response(b"small", {"Content-Length": "11"})
    with pytest.raises(ResponseTooLarge):
        read_bounded(response, 10)
    assert response.body.tell() == 0


def test_body_over_limit_without_content_length_is_rejected() -> None:
    response = Response(b'x' * 11)
    with pytest.raises(ResponseTooLarge):
        read_bounded(response, 10)


def test_chunked_style_body_is_read_only_to_limit_plus_one() -> None:
    response = Response(b"x" * 100)
    with pytest.raises(ResponseTooLarge):
        read_bounded(response, 10)
    assert response.body.tell() == 11


def test_json_response_rejects_wrong_content_type() -> None:
    response = Response(b"{}", {"Content-Type": "text/html", "Content-Length": "2"})
    with pytest.raises(UnexpectedContentType):
        read_json_response(response)
    assert response.body.tell() == 0


def test_production_service_url_requires_https_outside_loopback() -> None:
    with pytest.raises(ValueError, match="must use https"):
        validate_service_url("EDUGRADE_API_BASE_URL", "http://api-gateway:8080", "production")
    validate_service_url("EDUGRADE_API_BASE_URL", "https://api-gateway:8443", "production")
    validate_service_url("EDUGRADE_API_BASE_URL", "http://127.0.0.1:8080", "production")

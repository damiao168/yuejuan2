from __future__ import annotations

import base64
import hashlib
import ipaddress
from collections.abc import Iterable
from dataclasses import dataclass
from http.client import IncompleteRead
from io import BytesIO
from typing import Any, BinaryIO
from urllib.parse import urlsplit

MAX_JSON_RESPONSE_BYTES = 4 * 1024 * 1024
MAX_IMAGE_RESPONSE_BYTES = 32 * 1024 * 1024
MAX_DOCUMENT_RESPONSE_BYTES = 100 * 1024 * 1024
_FILE_READ_CHUNK_BYTES = 64 * 1024


class ResponseValidationError(RuntimeError):
    """HTTP 响应未通过 Worker 的大小或内容检查。"""


class ResponseTooLarge(ResponseValidationError):
    pass


class UnexpectedContentType(ResponseValidationError):
    pass


@dataclass(frozen=True)
class FileExpectation:
    size_bytes: int
    sha256: str


def validate_service_url(name: str, value: str, environment: str = "development") -> None:
    try:
        parsed = urlsplit(value)
        _ = parsed.port
    except ValueError as exc:
        raise ValueError(f"{name} must be a valid HTTP(S) URL") from exc
    if (
        parsed.scheme not in {"http", "https"}
        or not parsed.hostname
        or parsed.username is not None
        or parsed.password is not None
        or parsed.query
        or parsed.fragment
    ):
        raise ValueError(f"{name} must be a valid HTTP(S) URL")
    production_like = environment.strip().lower() not in {"", "local", "development", "dev", "test"}
    if production_like and parsed.scheme != "https" and not _loopback_host(parsed.hostname):
        raise ValueError(f"{name} must use https outside loopback in production-like environments")


def _loopback_host(hostname: str) -> bool:
    # 只接受 localhost 或回环 IP 字面量，不因域名当前解析到本机就放宽 HTTPS 要求。
    if hostname.lower() == "localhost":
        return True
    try:
        return ipaddress.ip_address(hostname).is_loopback
    except ValueError:
        return False


def _header(response: Any, name: str) -> str | None:
    headers = getattr(response, "headers", None)
    if headers is None:
        return None
    value = headers.get(name)
    return None if value is None else str(value).strip()


def _declared_length(response: Any, limit: int) -> int | None:
    if limit <= 0:
        raise ValueError("response limit must be positive")
    content_length = _header(response, "Content-Length")
    declared = None
    if content_length:
        try:
            declared = int(content_length, 10)
        except ValueError as exc:
            raise ResponseValidationError("response Content-Length is invalid") from exc
        if declared < 0:
            raise ResponseValidationError("response Content-Length is invalid")
        if declared > limit:
            raise ResponseTooLarge(f"response exceeds {limit} bytes")
    return declared


def _validate_file_length(declared: int | None, actual: int) -> None:
    if declared is not None and actual != declared:
        if actual < declared:
            raise ConnectionError("file response ended before Content-Length")
        raise ResponseValidationError("file response exceeds Content-Length")


def read_bounded(response: Any, limit: int, *, require_full_length: bool = False) -> bytes:
    declared = _declared_length(response, limit)
    # 多读一个字节用于判定超限，不能只信缺失或与实际不符的 Content-Length。
    body = response.read(limit + 1)
    if len(body) > limit:
        raise ResponseTooLarge(f"response exceeds {limit} bytes")
    if require_full_length:
        _validate_file_length(declared, len(body))
    return body


def _file_digest(response: Any) -> str | None:
    # 旧网关可以省略摘要；新网关的完整对象响应约定只发送一项 SHA-256。
    digest = _header(response, "Content-Digest")
    get_all = getattr(getattr(response, "headers", None), "get_all", None)
    if get_all is not None and len(get_all("Content-Digest", [])) > 1:
        raise ResponseValidationError("file response SHA-256 verification failed")
    return digest


def _validate_file_digest(expected: str, digest: bytes) -> None:
    encoded = base64.b64encode(digest).decode("ascii")
    if expected != f"sha-256=:{encoded}:":
        raise ResponseValidationError("file response SHA-256 verification failed")


def read_file_response(response: Any, limit: int, *, expected: FileExpectation | None = None) -> bytes:
    if expected is not None:
        destination = BytesIO()
        copy_file_response(response, destination, limit, expected=expected)
        return destination.getvalue()
    digest = _file_digest(response)
    try:
        body = read_bounded(response, limit, require_full_length=True)
    except IncompleteRead:
        raise ConnectionError("file response ended before its last chunk") from None
    if digest is not None:
        _validate_file_digest(digest, hashlib.sha256(body).digest())
    return body


def copy_file_response(response: Any, destination: BinaryIO, limit: int, *, expected: FileExpectation | None = None) -> None:
    """分块写入并校验文件响应。调用方负责在失败后丢弃未通过校验的文件。"""
    digest = _file_digest(response)
    declared = _declared_length(response, limit)
    if expected is not None:
        # 票据绑定的是完整原始字节。不能让响应头更改接收范围或替换票据摘要。
        get_all = getattr(getattr(response, "headers", None), "get_all", None)
        if (get_all is not None and len(get_all("Content-Length", [])) > 1) or (declared is not None and declared != expected.size_bytes):
            raise ResponseValidationError("file response Content-Length differs from ticket")
        limit = min(limit, expected.size_bytes)
    hasher = hashlib.sha256()
    total = 0
    try:
        # 达到上限后最多再读 1 字节，以区分恰好符合上限和实际超限。
        while chunk := response.read(min(_FILE_READ_CHUNK_BYTES, limit - total + 1)):
            total += len(chunk)
            if total > limit:
                raise ResponseTooLarge(f"response exceeds {limit} bytes")
            if destination.write(chunk) != len(chunk):
                raise OSError("file response could not be written completely")
            if digest is not None or expected is not None:
                hasher.update(chunk)
    except IncompleteRead:
        raise ConnectionError("file response ended before its last chunk") from None
    _validate_file_length(declared, total)
    if expected is not None and (total != expected.size_bytes or hasher.hexdigest() != expected.sha256):
        raise ResponseValidationError("file response size or SHA-256 differs from ticket")
    if digest is not None:
        _validate_file_digest(digest, hasher.digest())


def read_json_response(
    response: Any,
    limit: int = MAX_JSON_RESPONSE_BYTES,
    accepted_types: Iterable[str] = ("application/json",),
) -> bytes:
    content_type = (_header(response, "Content-Type") or "").split(";", 1)[0].strip().lower()
    accepted = {item.strip().lower() for item in accepted_types}
    if content_type not in accepted and not content_type.endswith("+json"):
        raise UnexpectedContentType("response Content-Type is not JSON")
    return read_bounded(response, limit)

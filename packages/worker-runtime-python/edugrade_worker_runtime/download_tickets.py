from __future__ import annotations

import base64
import ipaddress
import json
import os
import re
import ssl
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from http.client import HTTPException
from typing import Any
from urllib import error, request
from urllib.parse import SplitResult, urlsplit

from .http import FileExpectation, ResponseValidationError, read_json_response
from .tracing import internal_request_headers

_ORIGIN_SETTING = "EDUGRADE_WORKER_OBJECT_ORIGIN"
_CA_SETTING = "EDUGRADE_WORKER_OBJECT_CA_FILE"
_LEASE_HEADERS = frozenset({
    "x-edugrade-worker-task-id", "x-edugrade-worker-lease-token",
    "x-edugrade-worker-service", "x-edugrade-worker-instance-id",
})
_FILE_PATH = re.compile(r"/api/v1/files/([a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12})/download")
_SHA256 = re.compile(r"[a-f0-9]{64}")
_TIMESTAMP = re.compile(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|\+00:00)")
_TICKET_RESPONSE_LIMIT = 16 * 1024
_MAX_REMAINING = timedelta(seconds=125)


@dataclass(frozen=True)
class _Ticket:
    url: str
    expected: FileExpectation
    expiry: datetime


class _NoRedirect(request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        fp.close()
        raise ResponseValidationError("object storage redirect rejected")


def _origin(parsed: SplitResult) -> tuple[str, str | None, int | None]:
    return parsed.scheme, parsed.hostname, parsed.port or {"http": 80, "https": 443}.get(parsed.scheme)


def _safe_url(url: str) -> SplitResult:
    if any(ord(character) <= 32 or ord(character) == 127 for character in url) or "\\" in url or "#" in url:
        raise ValueError("invalid URL")
    parsed = urlsplit(url)
    port = parsed.port
    if parsed.scheme not in {"http", "https"} or not parsed.hostname or parsed.username is not None or parsed.password is not None:
        raise ValueError("invalid URL origin")
    if port == 0:
        raise ValueError("invalid URL port")
    return parsed


def _allowed_http(host: str) -> bool:
    environment = os.environ.get("EDUGRADE_ENV", "development").strip().lower()
    if environment not in {"local", "development", "dev", "test"}:
        return False
    try:
        return ipaddress.ip_address(host).is_loopback
    except ValueError:
        return False


class WorkerFileDownloads:
    """默认沿用网关代理。配置私有对象来源后，只为当前租约下的普通文件申请票据。"""

    def __init__(self) -> None:
        value = os.environ.get(_ORIGIN_SETTING, "").strip()
        self._origin: tuple[str, str | None, int | None] | None = None
        self._object_open: Callable[..., Any] | None = None
        if not value:
            return
        try:
            parsed = _safe_url(value)
            if parsed.path not in {"", "/"} or "?" in value or (parsed.scheme == "http" and not _allowed_http(parsed.hostname or "")):
                raise ValueError
        except ValueError:
            raise ValueError(f"{_ORIGIN_SETTING} must be a pinned HTTPS origin") from None
        self._origin = _origin(parsed)
        tls = ssl.create_default_context()
        ca_file = os.environ.get(_CA_SETTING, "").strip()
        if ca_file:
            try:
                tls.load_verify_locations(cafile=ca_file)
            except (OSError, ValueError):
                raise ValueError(f"{_CA_SETTING} could not be loaded") from None
        # 对象 URL 自带短效权限。独立 opener 不经过环境代理，也不转发网关令牌、租约、Cookie 或追踪头。
        self._object_open = request.build_opener(request.ProxyHandler({}), _NoRedirect(), request.HTTPSHandler(context=tls)).open

    @property
    def direct_storage_configured(self) -> bool:
        return self._object_open is not None

    def put_worker_output(
        self, ticket: dict[str, Any], content: bytes, content_type: str, sha256: str, *, timeout: float,
    ) -> None:
        if self._object_open is None or _SHA256.fullmatch(sha256) is None:
            raise ResponseValidationError("object storage upload is unavailable")
        headers = ticket.get("upload_headers")
        expected = {
            "content-type": content_type,
            "content-length": str(len(content)),
            "if-none-match": "*",
            "x-amz-checksum-sha256": base64.b64encode(bytes.fromhex(sha256)).decode("ascii"),
        }
        if (not isinstance(headers, dict) or len(headers) != len(expected)
                or any(not isinstance(name, str) for name in headers)
                or {name.lower(): value for name, value in headers.items()} != expected
                or ticket.get("expected_sha256") != sha256):
            raise ResponseValidationError("object upload does not match local file")
        url = ticket.get("upload_url")
        expiry = self._ticket_target_expiry(url, ticket.get("expires_at"))
        remaining = (expiry - datetime.now(UTC)).total_seconds()
        if remaining <= 0:
            raise ResponseValidationError("object upload ticket expired")
        # 只发送本地核对过的四个签名头。对象请求不继承任何网关认证或任务头。
        direct = request.Request(url, data=content, headers=expected, method="PUT")
        try:
            with self._object_open(direct, timeout=min(timeout, remaining)) as response:
                if response.status != 200:
                    raise ResponseValidationError("object storage did not acknowledge the upload")
        except error.HTTPError as exc:
            status = exc.code
            exc.close()
            # 已写入的同一对象会拒绝覆盖。调用方仍必须在网关复验摘要和租约后提交。
            if status == 412:
                return
            if status in {408, 429} or status >= 500:
                raise ConnectionError("object storage temporarily unavailable") from None
            raise ResponseValidationError("object storage rejected the upload") from None
        except (OSError, ValueError, HTTPException):
            raise ConnectionError("object storage upload failed") from None

    @contextmanager
    def open(self, gateway_request: request.Request, open_gateway: Callable[..., Any], limit: int, *, timeout: float) -> Iterator[tuple[Any, FileExpectation | None]]:
        ticket_request = self._ticket_request(gateway_request)
        ticket = None if ticket_request is None else self._get_ticket(ticket_request, open_gateway, limit, timeout)
        if ticket is None:
            with open_gateway(gateway_request, timeout=timeout) as response:
                yield response, None
            return
        with self._direct_response(ticket, timeout) as response:
            yield response, ticket.expected

    def _ticket_request(self, gateway_request: request.Request) -> request.Request | None:
        if self._origin is None:
            return None
        target = urlsplit(gateway_request.full_url)
        file = _FILE_PATH.fullmatch(target.path)
        if file is None or "?" in gateway_request.full_url or target.fragment:
            return None
        headers = {key.lower(): value for key, value in gateway_request.header_items()}
        if not headers.get("authorization") or any(not headers.get(key) for key in _LEASE_HEADERS):
            return None
        ticket_path = f"/api/v1/internal/worker/files/{file[1]}/download-ticket"
        selected = {key: headers[key] for key in _LEASE_HEADERS | {"authorization"}}
        # 票据控制请求沿用任务 trace，但与备用的网关文件下载各有独立请求 ID。
        selected.update(internal_request_headers(headers.get("x-trace-id")))
        selected["Accept"] = "application/json"
        return request.Request(target._replace(path=ticket_path).geturl(), headers=selected, method="POST")

    def _get_ticket(self, ticket_request: request.Request, open_gateway: Callable[..., Any], limit: int, timeout: float) -> _Ticket | None:
        for attempt in range(2):
            try:
                with open_gateway(ticket_request, timeout=min(timeout, 15)) as response:
                    payload = json.loads(read_json_response(response, limit=_TICKET_RESPONSE_LIMIT))
            except error.HTTPError as exc:
                if attempt == 0 and ticket_feature_unavailable(exc, {501: "file_download_ticket_unavailable", 404: "route_not_found"}):
                    return None
                exc.close()
                raise
            except (ValueError, HTTPException):
                raise ResponseValidationError("download ticket JSON is invalid") from None
            ticket = self._parse_ticket(payload, limit)
            if ticket.expiry > datetime.now(UTC):
                return ticket
            # 只向原租约续取一次已过期票据。授权失败和内容校验失败不能转走旧下载路径。
        raise ResponseValidationError("download ticket expired")

    def _parse_ticket(self, payload: Any, limit: int) -> _Ticket:
        if not isinstance(payload, dict):
            raise ResponseValidationError("download ticket is invalid")
        url, size = payload.get("url"), payload.get("size_bytes")
        sha, expires = payload.get("sha256"), payload.get("expires_at")
        if (not isinstance(sha, str) or _SHA256.fullmatch(sha) is None
                or type(size) is not int or not 0 < size <= limit):
            raise ResponseValidationError("download ticket fields are invalid")
        expiry = self._ticket_target_expiry(url, expires)
        return _Ticket(url, FileExpectation(size, sha), expiry)

    def _ticket_target_expiry(self, url: Any, expires: Any) -> datetime:
        if not isinstance(url, str) or not isinstance(expires, str) or _TIMESTAMP.fullmatch(expires) is None:
            raise ResponseValidationError("object ticket fields are invalid")
        try:
            parsed = _safe_url(url)
            expiry = datetime.fromisoformat(expires)
            if _origin(parsed) != self._origin or parsed.path in {"", "/"} or not parsed.query:
                raise ValueError
        except ValueError:
            raise ResponseValidationError("object ticket origin or expiry is invalid") from None
        # 票据最长两分钟，容许少量网关与 Worker 时钟差。
        if expiry - datetime.now(UTC) > _MAX_REMAINING:
            raise ResponseValidationError("object ticket validity is too long")
        return expiry

    @contextmanager
    def _direct_response(self, ticket: _Ticket, timeout: float) -> Iterator[Any]:
        assert self._object_open is not None
        try:
            direct = request.Request(ticket.url, headers={"Accept-Encoding": "identity"}, method="GET")
            with self._object_open(direct, timeout=timeout) as response:
                if (response.status != 200 or response.headers.get("Content-Range") is not None
                        or response.headers.get("Content-Encoding", "identity").strip().lower() != "identity"):
                    raise ResponseValidationError("object storage did not return the full unencoded file")
                yield response
        except error.HTTPError as exc:
            status = exc.code
            exc.close()
            if status in {408, 429} or status >= 500:
                raise ConnectionError("object storage temporarily unavailable") from None
            raise ResponseValidationError("object storage rejected the download") from None
        except (OSError, ValueError, HTTPException):
            # 原始 HTTP 异常可能保留带签名的 URL。对外只保留稳定信息。
            raise ConnectionError("object storage download failed") from None


def ticket_feature_unavailable(exc: error.HTTPError, codes: dict[int, str]) -> bool:
    """只按对应状态及稳定错误码启用兼容传输。"""
    expected = codes.get(exc.code)
    if expected is None:
        return False
    try:
        payload = json.loads(read_json_response(exc, limit=_TICKET_RESPONSE_LIMIT))
    except (OSError, ValueError, ResponseValidationError, HTTPException):
        return False
    details = payload.get("error") if isinstance(payload, dict) else None
    if isinstance(details, dict) and details.get("code") == expected:
        exc.close()
        return True
    return False

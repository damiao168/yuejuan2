from __future__ import annotations

import base64
import os
import ssl
import threading
from collections.abc import Callable
from dataclasses import dataclass, field
from functools import lru_cache
from typing import Any, Self
from urllib import error, request
from urllib.parse import unquote, urlsplit

from urllib3 import HTTPResponse, PoolManager, ProxyManager
from urllib3.exceptions import HTTPError as PoolHTTPError
from urllib3.exceptions import SSLError as PoolSSLError
from urllib3.util import Timeout, parse_url

_POOL_ORIGINS = 4
_POOL_CONNECTIONS_PER_ORIGIN = 8
_POOL_WAIT_SECONDS = 5.0
_REDIRECT_STATUSES = {301, 302, 303, 307, 308}

_POOL_LOCK = threading.Lock()


class GatewayRequestError(RuntimeError):
    def __init__(
        self, message: str, *, status_code: int | None = None, retry_after: float | None = None,
        retryable: bool | None = None,
    ) -> None:
        super().__init__(message)
        self.status_code = status_code
        self.retry_after = retry_after
        self.retryable = retryable


class SessionRefreshError(GatewayRequestError):
    """保留认证失败的分类，调用方可独立决定任务处理和轮询策略。"""


@lru_cache(maxsize=3)
def _transport_pool(proxy: str, _trust_settings: tuple[str | None, str | None]) -> PoolManager:
    # 系统及可选私有 CA 由 Python 加载。信任配置变化时，旧连接不能继续用于新配置。
    tls = ssl.create_default_context()
    if not proxy:
        return PoolManager(num_pools=_POOL_ORIGINS, maxsize=_POOL_CONNECTIONS_PER_ORIGIN, block=True, ssl_context=tls)
    try:
        parsed = urlsplit(proxy if "://" in proxy else f"http://{proxy}")
        if parsed.scheme not in {"http", "https"} or not parsed.hostname:
            raise ValueError("unsupported proxy origin")
        headers = None
        if parsed.username and parsed.password:
            credentials = f"{unquote(parsed.username)}:{unquote(parsed.password)}".encode()
            headers = {"Proxy-Authorization": "Basic " + base64.b64encode(credentials).decode("ascii")}
        return ProxyManager(
            f"{parsed.scheme}://{parsed.netloc.rsplit('@', 1)[-1]}", proxy_headers=headers,
            num_pools=_POOL_ORIGINS, maxsize=_POOL_CONNECTIONS_PER_ORIGIN, block=True,
            ssl_context=tls, proxy_ssl_context=tls,
        )
    except (PoolHTTPError, ValueError):
        raise error.URLError("invalid gateway proxy configuration") from None


def _pool_for_request(req: request.Request) -> PoolManager:
    proxy = "" if request.proxy_bypass(req.host) else request.getproxies().get(req.type, "")
    trust = (os.environ.get("SSL_CERT_FILE"), os.environ.get("SSL_CERT_DIR"))
    # 多个任务可能同时首次使用相同配置。先共用同一连接池才能执行连接上限。
    with _POOL_LOCK:
        return _transport_pool(proxy, trust)


class _GatewayResponse:
    def __init__(self, response: HTTPResponse) -> None:
        self._response = response
        self.headers = response.headers
        self.status = response.status

    def __enter__(self) -> Self:
        return self

    def __exit__(self, *_exc: object) -> None:
        self.close()

    @property
    def closed(self) -> bool:
        return self._response.closed

    def read(self, size: int = -1) -> bytes:
        try:
            return self._response.read(None if size < 0 else size)
        except PoolHTTPError as exc:
            raise error.URLError("gateway response read failed") from exc

    def close(self) -> None:
        # 响应完整读取后 urllib3 会归还连接；提前退出时先断开，再归还池中的名额。
        try:
            self._response.close()
        finally:
            self._response.release_conn()


def open_gateway_request(req: request.Request, *, timeout: float) -> _GatewayResponse:
    try:
        # 认领和完成回调不能在传输层重发。仅会话层知道何时允许原请求重放。
        response = _pool_for_request(req).urlopen(
            req.get_method(), req.full_url, body=req.data, headers=dict(req.header_items()),
            timeout=Timeout(total=timeout), pool_timeout=min(timeout, _POOL_WAIT_SECONDS),
            retries=False, redirect=False, preload_content=False, decode_content=False,
        )
    except PoolSSLError as exc:
        if exc.args and isinstance(exc.args[0], ssl.SSLCertVerificationError):
            raise error.URLError(exc.args[0]) from None
        raise error.URLError("gateway TLS request failed") from exc
    except PoolHTTPError as exc:
        raise error.URLError("gateway request failed") from exc
    wrapped = _GatewayResponse(response)
    if 200 <= response.status < 300:
        return wrapped
    if response.status in _REDIRECT_STATUSES:
        # 即使 Location 同源，也不能把令牌或原请求的能力头转发到另一个地址。
        wrapped.close()
        raise error.HTTPError(req.full_url, response.status, "redirects are not allowed", response.headers, None)
    # 保留调用方读取重复资产或旧网关票据错误的接口，调用方负责结束响应。
    raise error.HTTPError(req.full_url, response.status, response.reason, response.headers, wrapped)


def trusted_gateway_url(base_url: str, path_or_url: str) -> str:
    candidate = path_or_url if path_or_url.lower().startswith(("http://", "https://")) else f"{base_url.rstrip('/')}/{path_or_url.lstrip('/')}"
    try:
        # 校验和实际传输必须看到相同的地址，先拒绝解析器可能剥离或重释的字符。
        if any(ord(char) <= 32 or ord(char) == 127 for char in candidate) or "\\" in candidate or "#" in candidate:
            raise ValueError("invalid URL characters")
        base = parse_url(base_url)
        target = parse_url(candidate)
    except (PoolHTTPError, ValueError) as exc:
        raise GatewayRequestError("service URL is invalid") from exc
    default_ports = {"http": 80, "https": 443}
    base_port = default_ports.get(base.scheme) if base.port is None else base.port
    target_port = default_ports.get(target.scheme) if target.port is None else target.port
    if (
        target.scheme not in default_ports
        or not target.host
        or target.scheme != base.scheme
        or target.host != base.host
        or target_port != base_port
        or target.port == 0
        or target.auth is not None
    ):
        raise GatewayRequestError("service URL must remain on the configured API origin")
    return candidate


@dataclass
class EduGradeWorkerClient:
    base_url: str
    tenant_code: str
    username: str
    password: str = field(repr=False)
    token: str | None = field(default=None, repr=False)
    _authentication_lock: Any = field(default_factory=threading.Lock, init=False, repr=False, compare=False)

    def login(self, *, timeout: float | None = None) -> None:
        raise NotImplementedError

    def open_with_session(
        self, req: request.Request, *, timeout: float, authenticate: bool,
        send: Callable[..., Any] = open_gateway_request,
    ) -> Any:
        trusted_gateway_url(self.base_url, req.full_url)
        try:
            return send(req, timeout=timeout)
        except error.HTTPError as exc:
            if exc.code != 401 or not authenticate:
                raise
            exc.close()

        # 心跳和业务请求可能同时遇到过期会话。获锁后对比被拒令牌，其他调用复用已刷新的会话。
        refresh_timeout = min(timeout, 10.0)
        if not self._authentication_lock.acquire(timeout=refresh_timeout):
            raise SessionRefreshError("session_refresh_busy")
        try:
            if not self.token or req.get_header("Authorization") == f"Bearer {self.token}":
                self.token = None
                try:
                    self.login(timeout=refresh_timeout)
                except GatewayRequestError as exc:
                    raise SessionRefreshError(
                        "session_refresh_failed", status_code=exc.status_code, retry_after=exc.retry_after,
                    ) from exc
            token = self.token
            if not token:
                raise SessionRefreshError("session_refresh_failed")
        finally:
            self._authentication_lock.release()

        # 只换会话令牌，原请求的字节、任务租约、追踪和幂等键用于同一次重试。
        req.add_header("Authorization", f"Bearer {token}")
        try:
            return send(req, timeout=timeout)
        except error.HTTPError as exc:
            if exc.code != 401:
                raise
            exc.close()
            # 较晚收到的 401 只能使本次令牌失效，不能覆盖其他请求刚刷新的会话。
            with self._authentication_lock:
                if self.token == token:
                    self.token = None
            raise SessionRefreshError("session_refresh_rejected", status_code=401) from exc

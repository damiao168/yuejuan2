from __future__ import annotations

import ipaddress
import json
import os
import ssl
import time
from contextlib import ExitStack
from http.server import BaseHTTPRequestHandler
from http.server import ThreadingHTTPServer as _ThreadingHTTPServer
from threading import Condition

from edugrade_worker_runtime import WorkerLoopRunner
from edugrade_worker_runtime.secrets import secret_from_env

from .parser import parse_restricted_latex
from .process_pool import WarmProcessPool, run_single
from .verifier import (
    normalize,
    solve,
    verify_equivalence,
    verify_transition,
)

MAX_BODY = 256 * 1024
REQUEST_DRAIN_SECONDS = 5
TLS_HANDSHAKE_SECONDS = 5


class _StopServing(Exception):
    pass


class ThreadingHTTPServer(_ThreadingHTTPServer):
    """停机时先停止接收新连接，给已接收的请求留出返回结果的时间。"""

    loop: WorkerLoopRunner

    def __init__(self, address, handler):
        self._drained = Condition()
        self._active = set()
        super().__init__(address, handler)

    def service_actions(self) -> None:
        # shutdown() 等待 serve_forever 返回，不能在同一线程调用。在两次轮询之间退出，
        # 避免信号打断线程启动或进程池持锁的操作。
        if self.loop.stopping:
            raise _StopServing

    def verify_request(self, request, _address) -> bool:
        if self.loop.stopping:
            return False
        # 在创建处理线程前登记，否则关停可能早于该线程第一次运行。
        with self._drained:
            self._active.add(request)
        return True

    def finish_request(self, request, client_address) -> None:
        if isinstance(request, ssl.SSLSocket):
            # 握手在请求线程中限时完成。失败的连接不进入 HTTP 解析，成功后恢复原有读写超时。
            timeout = request.gettimeout()
            request.settimeout(TLS_HANDSHAKE_SECONDS)
            try:
                request.do_handshake()
            except OSError:
                return
            request.settimeout(timeout)
        super().finish_request(request, client_address)

    def shutdown_request(self, request) -> None:
        try:
            super().shutdown_request(request)
        finally:
            with self._drained:
                self._active.discard(request)
                if not self._active:
                    self._drained.notify_all()

    def server_close(self) -> None:
        super().server_close()
        # 半开的连接不能无限期阻止进程池退出。这里只限制停机等待，不延长计算的独立截止时间。
        with self._drained:
            self._drained.wait_for(lambda: not self._active, timeout=REQUEST_DRAIN_SECONDS)


def _execute(operation: str, payload: dict[str, object]) -> dict[str, object]:
    if operation == "__test_sleep__":
        time.sleep(float(payload.get("seconds", 0)))
        return {"status": "completed"}
    domain = payload.get("domain", {})
    if not isinstance(domain, dict):
        raise TypeError("domain must be an object")
    if operation == "normalize":
        ast = payload.get("ast") or parse_restricted_latex(str(payload["latex"]))
        if not isinstance(ast, dict):
            raise TypeError("ast must be an object")
        return {"ast": ast, **normalize(ast, domain)}
    if operation == "verify-equivalence":
        return verify_equivalence(payload["left_ast"], payload["right_ast"], domain).__dict__
    if operation == "verify-transition":
        return verify_transition(payload["previous_ast"], payload["next_ast"], domain).__dict__
    if operation == "solve":
        return solve(payload["ast"], str(payload["variable"]), domain)
    raise ValueError("unknown operation")


def run_bounded(operation: str, payload: dict[str, object], timeout_seconds: float) -> dict[str, object]:
    return run_single(_execute, operation, payload, timeout_seconds)


def _warm_sympy() -> None:
    left = parse_restricted_latex("(x+1)^2")
    right = parse_restricted_latex("x^2+2x+1")
    if verify_equivalence(left, right).status != "verified":
        raise RuntimeError("math verification warmup did not verify its identity")


class Handler(BaseHTTPRequestHandler):
    server_version = "EduGradeMathVerify/1"

    def do_GET(self) -> None:
        if self.path == "/healthz":
            self._json(200, {"status": "ok"})
            return
        self._json(404, {"error": "not_found"})

    def do_POST(self) -> None:
        token = self.server.internal_token
        if len(token) < 32 or self.headers.get("X-EduGrade-Internal-Token") != token:
            self._json(401, {"error": "unauthorized"})
            return
        try:
            length = int(self.headers.get("Content-Length", "0"))
            if length <= 0 or length > MAX_BODY:
                raise ValueError("invalid body size")
            payload = json.loads(self.rfile.read(length))
            if not isinstance(payload, dict):
                raise TypeError("request body must be an object")
            operations = {
                "/internal/math/normalize": "normalize",
                "/internal/math/verify-equivalence": "verify-equivalence",
                "/internal/math/verify-transition": "verify-transition",
                "/internal/math/solve": "solve",
            }
            operation = operations.get(self.path)
            if operation is None:
                self._json(404, {"error": "not_found"})
                return
            timeout_seconds = float(os.environ.get("EDUGRADE_MATH_VERIFY_TIMEOUT_SECONDS", "3"))
            result = self.server.worker_pool.run(operation, payload, timeout_seconds)
            self._json(200, result)
        except (KeyError, TypeError, ValueError) as exc:
            self._json(422, {"status": "uncertain", "reason_code": "unsupported_expression", "message": str(exc)})
        except Exception:  # noqa: BLE001 - 符号计算失败时必须拒绝放行。
            self._json(200, {"status": "uncertain", "relation": "unknown", "reason_code": "verification_failed"})

    def log_message(self, _format: str, *_args: object) -> None:
        return

    def _json(self, status: int, payload: object) -> None:
        raw = json.dumps(payload, ensure_ascii=False, default=list).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)


def _allow_insecure_loopback_http() -> bool:
    raw = os.environ.get("EDUGRADE_MATH_VERIFY_ALLOW_INSECURE_LOOPBACK_HTTP", "false").strip().lower()
    if raw not in {"true", "false"}:
        raise ValueError("EDUGRADE_MATH_VERIFY_ALLOW_INSECURE_LOOPBACK_HTTP must be true or false")
    return raw == "true"


def _validate_listener_policy(environment: str, host: str, allow_http: bool, has_certificate: bool) -> None:
    # 不接受字符串或整数的真值；只有明确的布尔授权才能进入开发明文例外。
    if type(allow_http) is not bool:
        raise ValueError("math verifier insecure HTTP opt-in must be a boolean")
    # IPv4Address 也接受整数；只接收字符串，避免直接调用绕过字面地址限制。
    if not isinstance(host, str):
        raise TypeError("EDUGRADE_MATH_VERIFY_HOST must be a string")
    if not host:
        raise ValueError("EDUGRADE_MATH_VERIFY_HOST must not be empty")
    if has_certificate:
        return
    if environment not in {"local", "development", "dev", "test"}:
        raise ValueError("math verifier TLS certificate and key are required in production-like environments")
    if allow_http is not True:
        raise ValueError("math verifier cleartext HTTP requires explicit insecure loopback opt-in")
    # AF_INET 监听器只允许字面 IPv4 回环例外，避免 DNS 解析或通配地址扩展明文暴露范围。
    try:
        address = ipaddress.IPv4Address(host)
    except ipaddress.AddressValueError as exc:
        raise ValueError("math verifier cleartext HTTP requires a literal IPv4 loopback host") from exc
    if not address.is_loopback:
        raise ValueError("math verifier cleartext HTTP requires a literal IPv4 loopback host")


def main() -> None:
    port = int(os.environ.get("EDUGRADE_MATH_VERIFY_PORT", "8092"))
    host = os.environ.get("EDUGRADE_MATH_VERIFY_HOST", "0.0.0.0").strip()
    cert_file = os.environ.get("EDUGRADE_MATH_VERIFY_TLS_CERT_FILE", "").strip()
    key_file = os.environ.get("EDUGRADE_MATH_VERIFY_TLS_KEY_FILE", "").strip()
    if bool(cert_file) != bool(key_file):
        raise ValueError("math verifier TLS certificate and key must be configured together")
    environment = os.environ.get("EDUGRADE_ENV", "production").strip().lower()
    # 缺省和未知环境都需要 TLS；所有明文例外检查必须在占用监听端口前完成。
    _validate_listener_policy(environment, host, _allow_insecure_loopback_http(), bool(cert_file))
    # 监听前读取一次凭据。冲突或坏文件拒绝启动，轮换文件后重启服务。
    token = secret_from_env("EDUGRADE_MATH_VERIFY_TOKEN", "")
    # 使用证书时，下方完成 TLS 封装后才处理请求；无证书的开发回环例外已在上面验证。
    with WorkerLoopRunner.handling_signals(0.5, health_file="") as loop, ExitStack() as resources:
        server = ThreadingHTTPServer((host, port), Handler)
        try:
            server.loop = loop
            server.internal_token = token
            if cert_file:
                context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
                context.minimum_version = ssl.TLSVersion.TLSv1_2
                context.load_cert_chain(cert_file, key_file)
                # 延迟握手，避免未发 ClientHello 的连接卡住主线程的停机检查。
                server.socket = context.wrap_socket(server.socket, server_side=True, do_handshake_on_connect=False)
            server.worker_pool = resources.enter_context(WarmProcessPool(_execute, initializer=_warm_sympy))
            if not loop.stopping:
                server.serve_forever()
        except _StopServing:
            pass
        finally:
            # TLS 初始化失败也要释放端口。先结束监听及请求，再由 ExitStack 回收预热的计算进程。
            server.server_close()

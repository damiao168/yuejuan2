"""认证和限流在读取请求体前完成。同步业务在线程中执行，探针只读取就绪缓存。"""

import asyncio
import hmac
import json
import os
import re
import sys
from contextlib import asynccontextmanager

import anyio
from edugrade_worker_runtime.tracing import internal_request_headers
from starlette.applications import Starlette
from starlette.middleware import Middleware
from starlette.requests import ClientDisconnect, Request
from starlette.responses import JSONResponse, Response
from starlette.routing import Route

from . import grading_service
from .errors import AgentError
from .grading_schemas import load_schemas
from .paper_stream import PaperStream
from .provider_circuit import generation_circuit

COMMON_ROUTES = frozenset({"/health", "/ready", "/metrics"})
# 与网关的请求编号格式一致。拒绝业务标签和不受控的请求头文本。
REQUEST_ID_PATTERN = re.compile(r"(?:[0-9a-fA-F]{16,64}|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|[0-9A-HJKMNP-TV-Z]{26})")


JSON_HEADERS = {"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff"}
BODY_IDLE_SECONDS = 30


def _log(event, request_id, **fields):
    record = {"event": event, "request_id": request_id, **fields}
    print(json.dumps(record, separators=(",", ":")), file=sys.stderr, flush=True)


def _json(payload, status=200, **headers):
    return JSONResponse(
        payload, status_code=status, headers={**JSON_HEADERS, **headers}, media_type="application/json; charset=utf-8"
    )


def _authorize(headers, token):
    supplied = headers.getlist("authorization")
    prefix = "Bearer "
    candidate = supplied[0][len(prefix):] if len(supplied) == 1 and supplied[0].startswith(prefix) else ""
    if not candidate or not hmac.compare_digest(candidate.encode("latin-1"), token.encode("utf-8")):
        raise AgentError("unauthorized", "valid service authentication is required", status=401)


def _content_length(headers, maximum):
    content_type = headers.get("content-type", "").split(";", 1)[0].strip().lower()
    if content_type != "application/json":
        raise AgentError("invalid_request", "Content-Type must be application/json", status=415)
    lengths = headers.getlist("content-length")
    if len(lengths) != 1 or "transfer-encoding" in headers or not re.fullmatch(r"[0-9]+", lengths[0]):
        raise AgentError("invalid_request", "Content-Length is required", status=411)
    try:
        length = int(lengths[0])
    except ValueError as exc:
        raise AgentError("invalid_request", "request body size is invalid", status=413) from exc
    if length <= 0 or length > maximum:
        raise AgentError("invalid_request", "request body size is invalid", status=413)
    return length


def _busy_error(headers, *, is_document):
    # 评分满载时已鉴权但未读正文。Go 按业务请求号核对错误，只用符合 v2 格式的单个幂等键关联这次拒绝。
    # 无法关联时不提示重试。正常受理后仍需核对正文，文档请求不使用评分幂等键。
    key = ""
    if not is_document:
        keys = headers.getlist("idempotency-key")
        if len(keys) == 1 and re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._:-]{7,127}", keys[0]):
            key = keys[0]
    return AgentError("model_unavailable", "service is busy", status=503,
                      retryable=is_document or bool(key), request_id=key)


class _HTTPBoundary:
    """X-Request-ID 只用于响应头和访问日志，业务请求编号及幂等键仍由各版本独立校验。"""

    def __init__(self, app, application, get_routes, post_routes, documents):
        self.app = app
        self.settings = application.settings
        self.get_routes = get_routes
        self.post_routes = post_routes
        self.documents = documents
        # 两类请求各自占用名额，包含上传和流式发送。大试卷不能耗尽默认入口的阅卷名额。
        self.grading_slots = anyio.CapacityLimiter(8)
        self.document_slots = anyio.CapacityLimiter(4)

    async def __call__(self, scope, receive, send):
        if scope["type"] != "http":
            await self.app(scope, receive, send)
            return

        request = Request(scope)
        supplied = request.headers.getlist("x-request-id")
        request_id = (supplied[0] if len(supplied) == 1 and REQUEST_ID_PATTERN.fullmatch(supplied[0])
                      else internal_request_headers()["X-Request-ID"])
        request.state.request_id = request_id
        method = request.method
        path = scope["path"]
        # Starlette 使用解码后的路径匹配，旧协议仅接受精确路径。未知路径和查询参数不得落日志。
        if scope.get("query_string") or scope.get("raw_path", path.encode()) != path.encode():
            path = "unmatched"
        route = path if path in self.get_routes or path in self.post_routes else "unmatched"
        started = False

        async def traced_send(message):
            nonlocal started
            if message["type"] == "http.response.start":
                started = True
                message["headers"].append((b"x-request-id", request_id.encode("ascii")))
                worker = {"worker_pid": os.getpid()} if self.settings.workers > 1 else {}
                _log("grading_agent_access", request_id, method=method if method in {"GET", "POST"} else "other",
                     route=route, status=message["status"], **worker)
            await send(message)

        slots = None
        try:
            if not (method == "GET" and path in self.get_routes or method == "POST" and path in self.post_routes):
                raise AgentError("invalid_request", "route not found", status=404)
            if path not in COMMON_ROUTES:
                _authorize(request.headers, self.settings.service_token)
            if method == "POST":
                is_document = self.documents is not None and path in self.documents.POST_ROUTES
                service = self.documents if is_document else grading_service
                maximum = service.max_request_bytes(path, self.settings.max_request_bytes)
                request.state.length = _content_length(request.headers, maximum)
                limiter = self.document_slots if is_document else self.grading_slots
                try:
                    limiter.acquire_nowait()
                except anyio.WouldBlock as exc:
                    raise _busy_error(request.headers, is_document=is_document) from exc
                slots = limiter
            await self.app(scope, receive, traced_send)
            return
        except ClientDisconnect:
            return
        except AgentError as exc:
            error = exc
        except Exception as exc:  # noqa: BLE001 - HTTP 边界不回显异常内容或模型凭据。
            _log("grading_agent_unhandled_error", request_id, error_type=type(exc).__name__)
            error = AgentError("internal_error", "grading-agent operation failed", status=500)
        finally:
            if slots is not None:
                slots.release()

        # 响应头一旦发送，禁止再写第二个 HTTP 状态。流式解析的业务失败由流内 error 事件表达。
        if not started:
            response = _json(error.payload(grading_service.schema_version(path)), error.status)
            if method == "POST":
                # 拒绝普通请求时正文可能仍在传输。直接断开 TLS 会截断错误响应；
                # 交给 h11 按已知长度丢弃迟到的正文。分帧异常、超限和超时仍须关闭。
                try:
                    _content_length(request.headers, self.settings.max_request_bytes)
                except AgentError:
                    response.headers["Connection"] = "close"
                if error.status not in (401, 404) or "expect" in request.headers:
                    response.headers["Connection"] = "close"
            await response(scope, receive, traced_send)


def _decode(body):
    try:
        return json.loads(body.decode("utf-8"))
    except (UnicodeDecodeError, ValueError, RecursionError) as exc:
        raise AgentError("invalid_request", "request body must be valid UTF-8 JSON", status=400) from exc


def create_app(application, *, service_name, enable_grading, enable_documents):
    get_routes = COMMON_ROUTES
    post_routes = frozenset()
    documents = None
    schemas = None
    if enable_grading:
        schemas = load_schemas(application.settings.contract_root)
        get_routes |= grading_service.GET_ROUTES
        post_routes |= grading_service.POST_ROUTES
    if enable_documents:
        # 专用评分进程不导入试卷和模板分析依赖。
        from . import document_ai_service

        documents = document_ai_service
        post_routes |= documents.POST_ROUTES

    # 探测线程单独计数，避免业务线程满载时饿死探测。模型 HTTPS 仍回到当前事件循环。
    readiness_slot = anyio.CapacityLimiter(1)

    async def refresh():
        while True:
            await asyncio.sleep(application.settings.model_readiness_cache_seconds)
            await anyio.to_thread.run_sync(application.refresh_readiness, limiter=readiness_slot)

    @asynccontextmanager
    async def lifespan(app):
        # 首次探测完成后再接流量。
        await anyio.to_thread.run_sync(application.refresh_readiness, limiter=readiness_slot)
        task = asyncio.create_task(refresh(), name="grading-agent-readiness")
        app.state.readiness_task = task
        try:
            yield
        finally:
            task.cancel()
            await asyncio.gather(task, return_exceptions=True)

    async def get(request):
        path = request.scope["path"]
        if path == "/metrics":
            return Response(generation_circuit.metrics(), media_type="text/plain; version=0.0.4; charset=utf-8")
        if path == "/health":
            health = {"service": service_name, "status": "healthy"}
            if enable_grading:
                health.update(mode=application.matrix.mode, capability_profile=application.matrix.profile_id)
            return _json(health)
        if path == "/ready":
            ready = application.readiness()
            runtime = "available" if ready else "unavailable"
            if not application.settings.model_base_url:
                runtime = "school_managed"
            return _json({
                "service": service_name,
                "status": "ready" if ready else "not_ready",
                "model_runtime": runtime,
            }, 200 if ready else 503)
        return _json(await anyio.to_thread.run_sync(grading_service.metadata, application, path))

    def execute(path, body, headers, request_id):
        payload = _decode(body)
        if documents is not None and path in documents.POST_ROUTES:
            if path == documents.PAPER_PARSE_PATH and "application/x-ndjson" in headers.get("Accept", "").lower():
                parser = documents.prepare_parser(application, payload)
                return PaperStream(parser, payload, request_id, _log)
            return _json(documents.execute(application, path, payload))
        suggestion, replayed = grading_service.execute(application, path, payload, headers, schemas)
        return _json(suggestion, **{"Idempotent-Replay": "true" if replayed else "false"})

    async def post(request):
        # 不调用 request.body() 无条件聚合。按声明长度逐块复核，截断或超额都不能交给业务执行。
        length = request.state.length
        body = bytearray()
        # 读包时已占用名额。客户端停传时释放名额，正常传输则随分块刷新空闲期限。
        try:
            async with asyncio.timeout(BODY_IDLE_SECONDS) as deadline:
                async for chunk in request.stream():
                    if len(body) + len(chunk) > length:
                        raise AgentError("invalid_request", "request body size is invalid", status=413)
                    body.extend(chunk)
                    deadline.reschedule(asyncio.get_running_loop().time() + BODY_IDLE_SECONDS)
        except TimeoutError as exc:
            raise AgentError("invalid_request", "request body timed out", status=408, retryable=True) from exc
        if len(body) != length:
            raise AgentError("invalid_request", "request body size is invalid", status=400)
        return await anyio.to_thread.run_sync(
            execute, request.scope["path"], body, request.headers, request.state.request_id
        )

    routes = [Route(path, get, methods=["GET"]) for path in sorted(get_routes)]
    routes += [Route(path, post, methods=["POST"]) for path in sorted(post_routes)]
    middleware = Middleware(
        _HTTPBoundary, application=application, get_routes=get_routes, post_routes=post_routes, documents=documents,
    )
    return Starlette(routes=routes, middleware=[middleware], lifespan=lifespan)

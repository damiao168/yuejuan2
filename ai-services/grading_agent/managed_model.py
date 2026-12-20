"""认证内部请求的模型连接转换；模型连接本身不授予最终评分权限。"""

import asyncio
import ipaddress
import json
import socket
import ssl
from dataclasses import replace
from functools import partial
from urllib.parse import urlsplit

import anyio
import httpcore

from .errors import AgentError
from .model import DashScopeNativeAdapter, OpenAICompatibleAdapter
from .provider_circuit import record_response_status
from .template_analysis_diagnostics import capture_provider_request

MAX_PROVIDER_ERROR_BYTES = 16 * 1024
MAX_PROVIDER_JSON_BYTES = 4_000_000


def _provider_error_code(raw):
    # 错误正文只用于提取安全错误码，解析失败不能覆盖已知的 HTTP 状态。
    if not raw:
        return None
    try:
        value = json.loads(raw)
    except (ValueError, RecursionError):
        return None
    error = value.get("error") if isinstance(value, dict) else None
    return error.get("code") if isinstance(error, dict) else None


class ManagedNativePaperAdapter(DashScopeNativeAdapter):
    def request_structured(self, request_id, messages, schema, name):
        messages = [*messages, {"role": "system", "content": "Return a JSON object matching this schema: " + json.dumps(schema, ensure_ascii=False)}]
        return super().request_structured(request_id, messages, schema, name)


def _endpoint(value):
    parsed = urlsplit(value)
    if (parsed.scheme != "https" or not parsed.hostname or parsed.username is not None
            or parsed.password is not None or parsed.query or parsed.fragment):
        raise ValueError("invalid managed endpoint")
    _ = parsed.port
    return parsed


def _validated_tls_context():
    """Build a client context that verifies both the chain and hostname."""
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    context.check_hostname = True
    context.verify_mode = ssl.CERT_REQUIRED
    context.load_default_certs()
    return context


def _prepare_request(payload):
    context = _validated_tls_context()
    if payload is not None:
        capture_provider_request(payload)
    return context


async def _public_address(host, port):
    addresses = await anyio.getaddrinfo(host, port, type=socket.SOCK_STREAM)
    ips = [ipaddress.ip_address(item[4][0]) for item in addresses]
    if not ips or any(not ip.is_global or ip.is_multicast for ip in ips):
        raise AgentError("model_request_rejected", "provider must use a public HTTPS endpoint", status=502)
    return str(ips[0])


async def _read_body(response, *, success):
    limit = MAX_PROVIDER_JSON_BYTES if success else MAX_PROVIDER_ERROR_BYTES
    headers = {key.lower(): value for key, value in response.headers}
    if success:
        media = headers.get(b"content-type", b"").partition(b";")[0].strip().lower()
        if media != b"application/json" and not media.endswith(b"+json"):
            raise ValueError("provider response is not JSON")
    if int(headers.get(b"content-length", b"0")) > limit:
        raise ValueError("provider response is too large")
    # 分块响应可以没有长度。超限立即关闭本次连接，不缓存余下的正文。
    data = bytearray()
    async for chunk in response.aiter_stream():
        if len(data) + len(chunk) > limit:
            raise ValueError("provider response is too large")
        data.extend(chunk)
    return data


async def _exchange(parsed, headers, timeout, payload, body):
    host = parsed.hostname.encode("idna").decode("ascii")
    port = parsed.port or 443
    url = httpcore.URL(scheme="https", host=host, port=port, target=parsed.path or "/")
    authority = f"[{host}]" if ":" in host else host
    headers = {**headers, "Host": authority if port == 443 else f"{authority}:{port}"}
    status = None
    try:
        # DNS、握手、写入和逐块读取共用总时限，供应商持续发送小块也不能无限续期。
        with anyio.fail_after(timeout):
            address = await _public_address(host, port)
            # 加载证书和计算图像摘要都可能耗时。使用独立执行器，避免等待当前业务线程已占用的名额。
            context = await asyncio.to_thread(_prepare_request, payload)
            # TCP 只接收已核对的数字地址，TLS 和 Host 仍用原主机名。每次直连一次，
            # 不读取代理配置、不跟随重定向、不重发可能已计费的请求。
            stream = await httpcore.AnyIOBackend().connect_tcp(host=address, port=port)
            connection = None
            try:
                stream = await stream.start_tls(ssl_context=context, server_hostname=host)
                connection = httpcore.AsyncHTTP11Connection(origin=url.origin, stream=stream)
                method = "GET" if payload is None else "POST"
                async with connection.stream(method, url, headers=headers, content=body) as response:
                    status = response.status
                    if payload is None:
                        return status, None
                    record_response_status(status)
                    return status, await _read_body(response, success=200 <= status < 300)
            finally:
                # 取消可能发生在 TLS 握手中，HTTP 连接尚未接管时也要关闭 TCP。
                if connection is None or not connection.is_closed():
                    with anyio.CancelScope(shield=True):
                        await stream.aclose()
    except (OSError, ValueError, httpcore.TimeoutException, httpcore.NetworkError, httpcore.ProtocolError) as exc:
        if status is not None and not 200 <= status < 300:
            return status, None
        if isinstance(exc, (TimeoutError, httpcore.TimeoutException)):
            raise TimeoutError("provider request timed out") from exc
        if isinstance(exc, ValueError):
            raise AgentError("model_output_invalid", "provider response is invalid", status=502) from exc
        if status is not None:
            raise AgentError("model_unavailable", "provider response could not be read", status=503, retryable=True) from exc
        raise OSError("provider HTTP request failed") from exc


def _run_exchange(parsed, headers, timeout, payload=None, body=None):
    # 适配器在业务线程中保留本次用量。先判断线程来源，再发请求，不能在协程失败后换入口重试。
    try:
        anyio.from_thread.check_cancelled()
    except anyio.NoEventLoopError:
        return anyio.run(_exchange, parsed, headers, timeout, payload, body)
    return anyio.from_thread.run(_exchange, parsed, headers, timeout, payload, body)


def public_model_ready(base_url, api_key, timeout):
    parsed = _endpoint(base_url + "/models")
    try:
        status, _ = _run_exchange(parsed, {"Authorization": f"Bearer {api_key}"}, timeout)
        return 200 <= status < 300
    except (AgentError, OSError):
        return False


def public_json_transport(url, payload, headers, timeout, *, retry_transient=False):
    """保持 HTTPS 证书校验，仅连接本次 DNS 查询验证过的公网地址。"""
    parsed = _endpoint(url)
    body = json.dumps(payload, ensure_ascii=False, allow_nan=False, separators=(",", ":")).encode("utf-8")
    native_input = payload.get("input")
    messages = payload.get("messages", [])
    if isinstance(native_input, dict):
        messages = [*messages, *native_input.get("messages", [])]
    # 原生视觉把图像放在 input.messages[].content[].image；不能误用纯文本的 2 MB 上限。
    multimodal = any(
        isinstance(message, dict)
        and isinstance(message.get("content"), list)
        and any(
            isinstance(part, dict) and (part.get("type") == "image_url" or isinstance(part.get("image"), str))
            for part in message["content"]
        )
        for message in messages
    )
    max_body_bytes = 48 * 1024 * 1024 if multimodal else 2_000_000
    if len(body) > max_body_bytes:
        raise AgentError("invalid_request", "document model request is too large", status=413)
    status, raw = _run_exchange(parsed, headers, timeout, payload, body)
    if not 200 <= status < 300:
        if status in {401, 403}:
            code = "model_auth_failed"
        elif status == 429:
            code = "model_rate_limited"
        elif retry_transient and status >= 500:
            code = "model_unavailable"
        else:
            code = "model_request_rejected"
        retryable = retry_transient and (status == 429 or status >= 500)
        raise AgentError(code, f"provider returned HTTP {status}",
                         status=503 if retryable else 502, retryable=retryable,
                         upstream_http_status=status, upstream_error_code=_provider_error_code(raw))
    return json.loads(raw)


def _compatible_transport(config, parsed, url, body, headers, timeout):
    body.pop("seed", None)
    if parsed.hostname == "api.deepseek.com" or config["model_name"].strip().lower().startswith("deepseek"):
        # 解析试卷不需要推理 token；显式关闭供应商默认思考，不依赖提示词后缀。
        body["thinking"] = {"type": "disabled"}
        body["reasoning_effort"] = "none"
    schema = body["response_format"]["json_schema"]["schema"]
    body["response_format"] = {"type": "json_object"}
    if any(isinstance(message.get("content"), list) for message in body["messages"] if isinstance(message, dict)):
        # 原图结构较密集，保留现有输出预算下限；本地仍按原 schema 校验结果。
        body["max_tokens"] = max(int(body.get("max_tokens", 0)), 8_192)
    schema_instruction = "Return a JSON object matching this schema: " + json.dumps(
        schema, ensure_ascii=False, separators=(",", ":")
    )
    messages = list(body["messages"])
    if messages and messages[0].get("role") == "system" and isinstance(messages[0].get("content"), str):
        messages[0] = {**messages[0], "content": messages[0]["content"] + "\n" + schema_instruction}
    else:
        messages.insert(0, {"role": "system", "content": schema_instruction})
    # 稳定的提示词和 schema 必须在每份试卷的图像之前，供供应商复用前缀缓存。
    body["messages"] = messages
    return public_json_transport(url, body, headers, timeout)


def paper_model(application, payload, *, require_visual_api=False):
    # 学校托管模型仅在当前解析请求内生效，同时移除凭据字段，避免进入后续题目内容。
    config = payload.pop("managed_model", None) if isinstance(payload, dict) else None
    if config is None:
        # 图像解析需要已配置的学校或全局 API；无模型时纯文本仍能走确定性解析。
        if (
            require_visual_api
            and isinstance(payload, dict)
            and payload.get("visual_pages")
            and not application.settings.model_base_url
        ):
            return None
        return application.model
    return create_managed_model(application.settings, config)


def create_managed_model(base_settings, config):
    """复用受控 HTTPS transport；调用方负责学校选择及冻结配置版本校验。"""
    try:
        if not isinstance(config, dict):
            raise TypeError("invalid managed model")
        fields = ("adapter_type", "base_url", "api_key", "model_name", "model_version")
        if any(not isinstance(config.get(key), str) or not config[key].strip() for key in fields):
            raise ValueError("missing managed model fields")
        if len(config["api_key"]) < 16 or len(config["api_key"]) > 1024:
            raise ValueError("invalid managed credential")
        parsed = _endpoint(config["base_url"])
        adapter = config["adapter_type"]
        if adapter not in {"openai_compatible", "dashscope_native"}:
            raise ValueError("unsupported managed adapter")
        if adapter == "dashscope_native" and (parsed.hostname != "dashscope.aliyuncs.com" or parsed.path.rstrip("/") != "/api/v1"):
            raise ValueError("invalid native endpoint")
        settings = replace(base_settings, model_base_url=config["base_url"].rstrip("/"),
                           model_api_key=config["api_key"], model_name=config["model_name"],
                           model_version=config["model_version"], adapter_type=adapter,
                           provider_key=str(config.get("provider_key") or adapter).strip())
        if adapter == "dashscope_native":
            return ManagedNativePaperAdapter(settings, transport=public_json_transport)
        return OpenAICompatibleAdapter(settings, transport=partial(_compatible_transport, config, parsed))
    except (ValueError, TypeError) as exc:
        raise AgentError("invalid_request", "school model configuration is invalid", status=400) from exc

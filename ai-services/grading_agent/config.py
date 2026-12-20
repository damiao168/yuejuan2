import ipaddress
import math
import os
from dataclasses import dataclass
from urllib.parse import urlsplit

from edugrade_worker_runtime.secrets import secret_from_env

from .grading_receipts import ReceiptConfig


def _integer(name, default, minimum, maximum):
    raw = os.getenv(name, str(default))
    try:
        value = int(raw)
    except ValueError as exc:
        raise ValueError(f"{name} must be an integer") from exc
    if value < minimum or value > maximum:
        raise ValueError(f"{name} must be between {minimum} and {maximum}")
    return value


def _float(name, default, minimum, maximum):
    raw = os.getenv(name, str(default))
    try:
        value = float(raw)
    except ValueError as exc:
        raise ValueError(f"{name} must be a number") from exc
    if not math.isfinite(value) or value < minimum or value > maximum:
        raise ValueError(f"{name} must be between {minimum} and {maximum}")
    return value


def _boolean(name, default):
    raw = os.getenv(name, "true" if default else "false")
    if raw == "true":
        return True
    if raw == "false":
        return False
    raise ValueError(f"{name} must be true or false")


@dataclass(frozen=True)
class Settings:
    environment: str = "production"
    host: str = "0.0.0.0"
    port: int = 8100
    service_token: str = ""
    model_base_url: str = ""
    model_api_key: str = ""
    model_name: str = ""
    model_version: str = ""
    provider_key: str = "openai_compatible"
    deployment_key: str = "api-default"
    adapter_type: str = "openai_compatible"
    deployment_region: str = "external"
    capability_profile: str = "local-pilot-v1"
    prompt_version: str = "subjective-governed-cn-subject-routing-v6"
    model_timeout_seconds: int = 230
    model_ready_timeout_seconds: int = 3
    model_readiness_cache_seconds: int = 10
    # 旧网关严格拒绝未知诊断字段；先升级接收端，再显式开启缓存读写拆分。
    cache_usage_diagnostics: bool = False
    model_queue_timeout_seconds: int = 5
    model_max_retries: int = 1
    model_context_tokens: int = 4096
    model_max_output_tokens: int = 384
    model_temperature: float = 0.0
    model_seed: int = 42
    max_request_bytes: int = 262144
    idempotency_ttl_seconds: int = 900
    idempotency_max_entries: int = 256
    receipt_config: ReceiptConfig | None = None
    contract_root: str = "/app/contracts/grading-agent/v1"
    prompt_root: str = "/app/prompts"
    tls_cert_file: str = ""
    tls_key_file: str = ""
    allow_insecure_loopback_http: bool = False
    workers: int = 1

    @classmethod
    def from_env(cls):
        adapter_type = os.getenv("EDUGRADE_GRADING_ADAPTER_TYPE", "openai_compatible").strip()
        settings = cls(
            environment=os.getenv("EDUGRADE_ENV", "production").strip().lower(),
            host=os.getenv("EDUGRADE_GRADING_AGENT_HOST", "0.0.0.0").strip(),
            port=_integer("EDUGRADE_GRADING_AGENT_PORT", 8100, 1, 65535),
            workers=_integer("EDUGRADE_GRADING_AGENT_WORKERS", 1, 1, 32),
            service_token=secret_from_env("EDUGRADE_GRADING_AGENT_TOKEN", ""),
            model_base_url=os.getenv("EDUGRADE_GRADING_MODEL_BASE_URL", "").strip().rstrip("/"),
            model_api_key=secret_from_env("EDUGRADE_GRADING_MODEL_API_KEY", ""),
            model_name=os.getenv("EDUGRADE_GRADING_MODEL_NAME", "").strip(),
            model_version=os.getenv("EDUGRADE_GRADING_MODEL_VERSION", "").strip(),
            provider_key=os.getenv("EDUGRADE_GRADING_PROVIDER_KEY", adapter_type).strip(),
            deployment_key=os.getenv(
                "EDUGRADE_GRADING_DEPLOYMENT_KEY", "api-default"
            ).strip(),
            adapter_type=adapter_type,
            deployment_region=os.getenv("EDUGRADE_GRADING_DEPLOYMENT_REGION", "external").strip(),
            capability_profile=os.getenv(
                "EDUGRADE_GRADING_CAPABILITY_PROFILE", "local-pilot-v1"
            ).strip(),
            prompt_version=os.getenv("EDUGRADE_GRADING_PROMPT_VERSION", "subjective-governed-cn-subject-routing-v6").strip(),
            model_timeout_seconds=_integer("EDUGRADE_GRADING_MODEL_TIMEOUT_SECONDS", 230, 1, 600),
            model_ready_timeout_seconds=_integer("EDUGRADE_GRADING_MODEL_READY_TIMEOUT_SECONDS", 3, 1, 30),
            model_readiness_cache_seconds=_integer("EDUGRADE_GRADING_MODEL_READINESS_CACHE_SECONDS", 10, 5, 60),
            cache_usage_diagnostics=_boolean("EDUGRADE_GRADING_CACHE_USAGE_DIAGNOSTICS", False),
            model_queue_timeout_seconds=_integer("EDUGRADE_GRADING_MODEL_QUEUE_TIMEOUT_SECONDS", 5, 0, 120),
            model_max_retries=_integer("EDUGRADE_GRADING_MODEL_MAX_RETRIES", 1, 0, 1),
            model_context_tokens=_integer("EDUGRADE_GRADING_MODEL_CONTEXT_TOKENS", 4096, 1024, 32768),
            model_max_output_tokens=_integer("EDUGRADE_GRADING_MODEL_MAX_OUTPUT_TOKENS", 384, 128, 4096),
            model_temperature=_float("EDUGRADE_GRADING_MODEL_TEMPERATURE", 0, 0, 2),
            model_seed=_integer("EDUGRADE_GRADING_MODEL_SEED", 42, 0, 2147483647),
            max_request_bytes=_integer("EDUGRADE_GRADING_MAX_REQUEST_BYTES", 262144, 1024, 2097152),
            idempotency_ttl_seconds=_integer("EDUGRADE_GRADING_IDEMPOTENCY_TTL_SECONDS", 900, 60, 86400),
            idempotency_max_entries=_integer("EDUGRADE_GRADING_IDEMPOTENCY_MAX_ENTRIES", 256, 1, 10000),
            receipt_config=ReceiptConfig.from_env(),
            contract_root=os.getenv("EDUGRADE_GRADING_CONTRACT_ROOT", "/app/contracts/grading-agent/v1"),
            prompt_root=os.getenv("EDUGRADE_GRADING_PROMPT_ROOT", "/app/prompts"),
            tls_cert_file=os.getenv("EDUGRADE_GRADING_AGENT_TLS_CERT_FILE", "").strip(),
            tls_key_file=os.getenv("EDUGRADE_GRADING_AGENT_TLS_KEY_FILE", "").strip(),
            allow_insecure_loopback_http=_boolean(
                "EDUGRADE_GRADING_AGENT_ALLOW_INSECURE_LOOPBACK_HTTP", False
            ),
        )
        settings._validate_credentials_and_listener()
        settings._validate_model_identity()
        return settings

    def _validate_credentials_and_listener(self):
        if type(self.workers) is not int or not 1 <= self.workers <= 32:
            raise ValueError("EDUGRADE_GRADING_AGENT_WORKERS must be between 1 and 32")
        if (
            len(self.service_token) < 32
            or self.service_token != self.service_token.strip()
            or any(character.isspace() for character in self.service_token)
        ):
            raise ValueError("EDUGRADE_GRADING_AGENT_TOKEN must contain at least 32 non-whitespace characters")
        if not isinstance(self.host, str) or not self.host:
            raise ValueError("EDUGRADE_GRADING_AGENT_HOST must be a non-empty string")
        if bool(self.tls_cert_file) != bool(self.tls_key_file):
            raise ValueError("grading-agent TLS certificate and key must be configured together")
        # 直接注入 Settings 时也只接受实际布尔值，不能用字符串或整数的真值开启明文监听。
        if type(self.allow_insecure_loopback_http) is not bool:
            raise ValueError("EDUGRADE_GRADING_AGENT_ALLOW_INSECURE_LOOPBACK_HTTP must be a boolean")
        if self.tls_cert_file:
            return
        try:
            address = ipaddress.ip_address(self.host)
        except ValueError:
            address = None
        # 明文仅用于显式开发环境、明确 opt-in 和 IPv4 字面回环地址；不解析 DNS，也不开放 IPv6。
        if (
            self.environment in {"local", "development", "dev", "test"}
            and self.allow_insecure_loopback_http is True
            and isinstance(address, ipaddress.IPv4Address)
            and address.is_loopback
        ):
            return
        raise ValueError(
            "grading-agent TLS certificate and key are required unless explicit development "
            "loopback HTTP is enabled"
        )

    def _validate_model_url(self):
        try:
            model_url = urlsplit(self.model_base_url)
            _ = model_url.port
        except ValueError as exc:
            raise ValueError("EDUGRADE_GRADING_MODEL_BASE_URL must be a valid HTTP(S) URL") from exc
        if (
            model_url.scheme not in {"http", "https"}
            or not model_url.hostname
            or model_url.username is not None
            or model_url.password is not None
            or model_url.query
            or model_url.fragment
        ):
            raise ValueError("EDUGRADE_GRADING_MODEL_BASE_URL must be a valid HTTP(S) URL")
        if self.is_test_model_url(model_url):
            return model_url
        if model_url.scheme != "https":
            raise ValueError("EDUGRADE_GRADING_MODEL_BASE_URL must use https")
        hostname = model_url.hostname.rstrip(".").lower()
        try:
            address = ipaddress.ip_address(hostname)
        except ValueError:
            address = None
        if hostname == "localhost" or (address is not None and not address.is_global):
            raise ValueError("EDUGRADE_GRADING_MODEL_BASE_URL must use a public address")
        return model_url

    def is_test_model_url(self, model_url):
        # 仅显式测试可访问本机协议桩或固定的 Compose 桩；开发部署仍使用真实外部 API。
        if self.environment != "test" or model_url.scheme != "http" or not model_url.hostname:
            return False
        if model_url.geturl() == "http://model-stub:8087/v1":
            return True
        try:
            return ipaddress.ip_address(model_url.hostname).is_loopback
        except ValueError:
            return False

    def _validate_model_identity(self):
        identity = {
            "EDUGRADE_GRADING_PROVIDER_KEY": self.provider_key,
            "EDUGRADE_GRADING_DEPLOYMENT_KEY": self.deployment_key,
            "EDUGRADE_GRADING_ADAPTER_TYPE": self.adapter_type,
            "EDUGRADE_GRADING_DEPLOYMENT_REGION": self.deployment_region,
            "EDUGRADE_GRADING_CAPABILITY_PROFILE": self.capability_profile,
        }
        if any(
            not value
            or len(value) > 128
            or any(character.isspace() for character in value)
            for value in identity.values()
        ):
            raise ValueError("provider and deployment identity fields must be non-empty bounded identifiers")
        if self.adapter_type not in {"openai_compatible", "dashscope_native"}:
            raise ValueError("EDUGRADE_GRADING_ADAPTER_TYPE is not enabled in this build")
        if not self.prompt_version:
            raise ValueError("prompt version must be configured")
        # 学校可以只使用各自托管的 API。全局配置一旦开始填写，就必须完整有效。
        if not self.model_base_url:
            if self.model_api_key or self.model_name or self.model_version or self.adapter_type != "openai_compatible":
                raise ValueError("EDUGRADE_GRADING_MODEL_BASE_URL must be configured for the global model API")
            return
        model_url = self._validate_model_url()
        # 原生协议仅允许固定供应商 HTTPS 根路径；兼容接口不应混用此适配器。
        if self.adapter_type == "dashscope_native" and (
            model_url.scheme, model_url.hostname, model_url.port or 443, model_url.path.rstrip("/")
        ) != ("https", "dashscope.aliyuncs.com", 443, "/api/v1"):
            raise ValueError("dashscope_native requires https://dashscope.aliyuncs.com/api/v1")
        if not 16 <= len(self.model_api_key.strip()) <= 1024:
            raise ValueError("EDUGRADE_GRADING_MODEL_API_KEY must contain 16 to 1024 characters")
        if not self.model_name or not self.model_version:
            raise ValueError("EDUGRADE_GRADING_MODEL_NAME and EDUGRADE_GRADING_MODEL_VERSION must be configured")

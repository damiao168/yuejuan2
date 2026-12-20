"""检查 Compose 部署配置和主机条件，使用只读 Docker 命令。"""

import ipaddress
import json
import math
import os
import re
import subprocess
import sys
from pathlib import Path
from urllib.parse import urlsplit

from compose_secrets import ComposeSecretError, effective_secret_settings
from model_credential_preflight import (
    ModelCredentialError,
    check_model_credentials,
    utf16_length,
)

COMPOSE_ROOT = Path(__file__).resolve().parents[1] / "docker-compose"
PROMPT_MANIFEST = COMPOSE_ROOT.parents[1] / "ai-services/prompts/manifest.json"
MAIN_COMPOSE_SERVICES = {
    "api-gateway", "db-migrate", "edugrade-worker", "grading-agent", "grafana", "image-quality-worker",
    "math-recognition-worker", "math-verification-worker", "minio", "minio-init", "nginx", "ocr-worker",
    "page-processing-worker", "paper-formula-worker", "postgres", "prometheus", "qdrant", "redis", "searxng",
    "student-api-gateway", "student-edge", "student-portal", "web-admin", "document-ai-service",
}
REQUIRED_SETTINGS = (
    "EDUGRADE_ENV",
    "EDUGRADE_SESSION_COOKIE_SECURE",
    "EDUGRADE_CORS_ALLOWED_ORIGINS",
    "EDUGRADE_TRUSTED_PROXY_CIDRS",
    "EDUGRADE_PROXY_IP",
    "EDUGRADE_COMPOSE_SUBNET",
    "EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY",
    "EDUGRADE_POSTGRES_DB",
    "EDUGRADE_POSTGRES_USER",
    "EDUGRADE_POSTGRES_PASSWORD",
    "EDUGRADE_POSTGRES_APP_USER",
    "EDUGRADE_POSTGRES_APP_PASSWORD",
    "EDUGRADE_POSTGRES_ADMIN_DSN",
    "EDUGRADE_POSTGRES_DSN",
    "EDUGRADE_POSTGRES_TENANT_RLS",
    "EDUGRADE_REDIS_USERNAME",
    "EDUGRADE_REDIS_PASSWORD",
    "EDUGRADE_AUTH_LIMITER_FAIL_CLOSED",
    "EDUGRADE_INTERNAL_API_BASE_URL",
    "EDUGRADE_INTERNAL_MATH_VERIFY_BASE_URL",
    "EDUGRADE_INTERNAL_TLS_PORT",
    "EDUGRADE_GRADING_AGENT_HEALTH_URL",
    "EDUGRADE_MATH_VERIFY_HEALTH_URL",
    "EDUGRADE_MINIO_ROOT_USER",
    "EDUGRADE_MINIO_ROOT_PASSWORD",
    "EDUGRADE_MINIO_APP_ACCESS_KEY",
    "EDUGRADE_MINIO_APP_SECRET_KEY",
    "EDUGRADE_MINIO_USE_SSL",
    "EDUGRADE_FILE_BUCKET",
    "EDUGRADE_BARCODE_HMAC_KEYS",
    "EDUGRADE_AI_SERVICE_URL",
    "EDUGRADE_GRADING_AGENT_TOKEN",
    "EDUGRADE_MATH_VERIFY_TOKEN",
    "EDUGRADE_AI_PROMPT_VERSION",
)
SERVICE_TLS_SETTINGS = (
    "EDUGRADE_INTERNAL_CA_FILE",
    "EDUGRADE_GRADING_AGENT_TLS_CERT_FILE",
    "EDUGRADE_GRADING_AGENT_TLS_KEY_FILE",
    "EDUGRADE_MATH_VERIFY_TLS_CERT_FILE",
    "EDUGRADE_MATH_VERIFY_TLS_KEY_FILE",
)
SERVICE_URLS = (
    ("EDUGRADE_AI_SERVICE_URL", "API-to-grading-agent transport"),
    ("EDUGRADE_GRADING_AGENT_HEALTH_URL", "grading-agent health probe"),
    ("EDUGRADE_INTERNAL_MATH_VERIFY_BASE_URL", "OCR-to-math-verifier transport"),
    ("EDUGRADE_MATH_VERIFY_HEALTH_URL", "math-verifier health probe"),
)
BASE_IMAGE_SETTINGS = (
    "EDUGRADE_GO_BUILD_IMAGE",
    "EDUGRADE_API_RUNTIME_IMAGE",
    "EDUGRADE_NODE_BUILD_IMAGE",
    "EDUGRADE_WEB_RUNTIME_IMAGE",
    "EDUGRADE_AI_PYTHON_IMAGE",
    "EDUGRADE_OCR_PYTHON_IMAGE",
    "EDUGRADE_QUALITY_PYTHON_IMAGE",
    "EDUGRADE_MATH_PYTHON_IMAGE",
    "EDUGRADE_PAGE_PROCESSING_PYTHON_IMAGE",
)
RUNTIME_IMAGE_SETTINGS = (
    "EDUGRADE_POSTGRES_IMAGE",
    "EDUGRADE_REDIS_IMAGE",
    "EDUGRADE_MINIO_IMAGE",
    "EDUGRADE_MINIO_MC_IMAGE",
    "EDUGRADE_API_GATEWAY_IMAGE",
    "EDUGRADE_DB_MIGRATE_IMAGE",
    "EDUGRADE_WEB_ADMIN_IMAGE",
    "EDUGRADE_GRADING_AGENT_IMAGE",
    "EDUGRADE_OCR_WORKER_IMAGE",
    "EDUGRADE_IMAGE_QUALITY_WORKER_IMAGE",
    "EDUGRADE_MATH_VERIFICATION_WORKER_IMAGE",
    "EDUGRADE_PAGE_PROCESSING_WORKER_IMAGE",
    "EDUGRADE_NGINX_IMAGE",
    "EDUGRADE_PROMETHEUS_IMAGE",
    "EDUGRADE_GRAFANA_IMAGE",
)
EXAMPLE_PASSWORD_SETTINGS = (
    "EDUGRADE_POSTGRES_PASSWORD",
    "EDUGRADE_POSTGRES_APP_PASSWORD",
    "EDUGRADE_REDIS_PASSWORD",
    "EDUGRADE_MINIO_ROOT_PASSWORD",
    "EDUGRADE_MINIO_APP_SECRET_KEY",
)
LOCAL_ENVIRONMENTS = {"local", "development", "dev", "test"}
# 与 Go strings.TrimSpace 使用同一组空白，包括复制配置时可能带入的 Unicode 空格。
REDIS_TLS_WHITESPACE = (
    " \t\n\v\f\r\u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006"
    "\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"
)
EXAMPLE_PASSWORD = re.compile(r"change_me|edugrade_dev", re.IGNORECASE)
EXAMPLE_TOKEN = re.compile(r"replace_with|change_me", re.IGNORECASE)
IMAGE_DIGEST = re.compile(r"[^\s@]+@sha256:[0-9a-f]{64}", re.IGNORECASE)


class PreflightError(Exception):
    """只包含可以输出的诊断，不附带 env 文件或 Docker 原始输出。"""


def load_settings(env_path):
    try:
        with env_path.open(encoding="utf-8-sig") as stream:
            values = {}
            for line in stream:
                line = line.strip()
                if not line or line.startswith("#"):
                    continue
                key, separator, value = line.partition("=")
                if not separator:
                    raise PreflightError("Invalid env line for key parsing.")
                values[key.strip()] = value.strip().strip('"').strip("'")
    except (OSError, UnicodeError):
        raise PreflightError("Cannot read the deployment env file.") from None

    # Compose 以宿主机显式变量为准，包括用于关闭文件内 profile 的空值。
    values.update((key, value) for key, value in os.environ.items() if key.startswith("EDUGRADE_"))
    values["COMPOSE_PROFILES"] = os.environ.get("COMPOSE_PROFILES", values.get("COMPOSE_PROFILES", ""))
    return values


def check_proxy(values, student_enabled):
    address = values["EDUGRADE_PROXY_IP"]
    subnet = values["EDUGRADE_COMPOSE_SUBNET"]
    # 只信任占用固定地址的 nginx。网段内其他容器能直连网关。
    if values["EDUGRADE_TRUSTED_PROXY_CIDRS"] != address + "/32":
        raise PreflightError("EDUGRADE_TRUSTED_PROXY_CIDRS must match the fixed nginx IPv4 address with /32.")
    try:
        proxy = ipaddress.IPv4Address(address)
        network_address, prefix_text = subnet.split("/")
        subnet_address = ipaddress.IPv4Address(network_address)
        prefix = int(prefix_text)
        if not 1 <= prefix <= 30 or not re.fullmatch(r"\s*[+-]?[0-9]+\s*", prefix_text):
            raise ValueError
    except ValueError:
        raise PreflightError("Compose proxy and subnet must be valid IPv4 addresses with a subnet prefix between 1 and 30.") from None
    network = ipaddress.IPv4Network((subnet_address, prefix), strict=False)
    if network.network_address != subnet_address or proxy not in network:
        raise PreflightError("The nginx IPv4 address must be inside the canonical Compose subnet.")
    if proxy in (network.network_address, network.broadcast_address):
        raise PreflightError("The nginx IPv4 address must be an assignable address inside the Compose subnet.")
    if not student_enabled:
        return

    # 学生入口是固定 /32 信任来源。项目网关和管理边缘地址都不能给学生代理使用。
    try:
        student_proxy = ipaddress.IPv4Address(values.get("EDUGRADE_STUDENT_PROXY_IP") or "172.30.24.11")
    except ValueError:
        raise PreflightError("EDUGRADE_STUDENT_PROXY_IP must be a valid IPv4 address.") from None
    if student_proxy not in network or student_proxy in (
        network.network_address, network.network_address + 1, network.broadcast_address, proxy
    ):
        raise PreflightError("EDUGRADE_STUDENT_PROXY_IP must be a free address inside the canonical Compose subnet.")
    port = values.get("EDUGRADE_STUDENT_EDGE_PORT") or "8092"
    if not re.fullmatch(r"[0-9]{1,5}", port) or not 1 <= int(port) <= 65535:
        raise PreflightError("EDUGRADE_STUDENT_EDGE_PORT must be a valid TCP port.")

    cookie_names = (
        values.get("EDUGRADE_SESSION_COOKIE_NAME") or "edugrade_session",
        values.get("EDUGRADE_DEVICE_COOKIE_NAME") or "edugrade_device",
        values.get("EDUGRADE_STUDENT_SESSION_COOKIE_NAME") or "edugrade_student_session",
        values.get("EDUGRADE_STUDENT_DEVICE_COOKIE_NAME") or "edugrade_student_device",
    )
    if len({name.strip() for name in cookie_names}) != len(cookie_names):
        raise PreflightError("Student and management session and device Cookie names must be distinct.")
    if any(not re.fullmatch(r"[!#$%&'*+.^_`|~0-9A-Za-z-]+", name) for name in cookie_names):
        raise PreflightError("Student and management session and device Cookie names must be valid HTTP tokens.")


def parse_http_url(value):
    value = value.strip()
    if re.search(r"[\x00-\x20\x7f]", value):
        return None
    try:
        url = urlsplit(value)
        _ = url.port
        if url.scheme in {"https", "http"} and url.hostname and not re.search(r"[\s/\\%]", url.hostname):
            return url
    except ValueError:
        pass
    return None


def valid_model_endpoint(value, environment):
    url = parse_http_url(value)
    if not url or url.username is not None or url.query or url.fragment:
        return False
    host = url.hostname.rstrip(".").lower()
    try:
        address = ipaddress.ip_address(host)
    except ValueError:
        address = None
    # 仅测试协议桩可使用 HTTP。真实调用还会在解析 DNS 后检查所有目标地址。
    if environment == "test" and url.scheme == "http":
        return value == "http://model-stub:8087/v1" or bool(address and address.is_loopback)
    return url.scheme == "https" and host != "localhost" and (address is None or address.is_global)


def check_global_model(values):
    # 学校托管的模型在请求中提供。全局连接可以留空，但配置了一部分就不能静默忽略。
    fields = ("EDUGRADE_GRADING_MODEL_BASE_URL", "EDUGRADE_GRADING_MODEL_NAME",
              "EDUGRADE_AI_MODEL_VERSION", "EDUGRADE_GRADING_MODEL_API_KEY")
    endpoint, _, _, key = (values.get(name, "").strip() for name in fields)
    adapter = values.get("EDUGRADE_AI_ADAPTER_TYPE", "openai_compatible").strip()
    if not any(values.get(name, "") for name in fields) and adapter == "openai_compatible":
        return
    for name in fields:
        if not values.get(name, "").strip():
            raise PreflightError(f"Global grading API configuration is incomplete: {name}")
    if not 16 <= len(key) <= 1024:
        raise PreflightError("EDUGRADE_GRADING_MODEL_API_KEY must contain 16 to 1024 characters.")
    if adapter not in ("openai_compatible", "dashscope_native"):
        raise PreflightError("EDUGRADE_AI_ADAPTER_TYPE must select a supported external API adapter.")
    if adapter == "dashscope_native" and endpoint.rstrip("/") != "https://dashscope.aliyuncs.com/api/v1":
        raise PreflightError("dashscope_native requires the governed DashScope API endpoint.")
    environment = values["EDUGRADE_ENV"].lower()
    if environment in LOCAL_ENVIRONMENTS and not valid_model_endpoint(endpoint.rstrip("/"), environment):
        raise PreflightError("Global grading API requires a public HTTPS endpoint without embedded credentials.")


def check_production(values, vector_enabled, qdrant_configured, redis_tls_enabled, student_enabled):
    def setting(key):
        return values.get("EDUGRADE_" + key, "").lower()

    auth_dsn = re.compile(r"sslmode=disable|change_me|edugrade_dev")
    rules = [
        (setting("SESSION_COOKIE_SECURE") != "true", "secure session cookie is required"),
        (EXAMPLE_PASSWORD.search(setting("POSTGRES_PASSWORD")), "PostgreSQL example password must be replaced"),
        (EXAMPLE_PASSWORD.search(setting("POSTGRES_APP_PASSWORD")) or utf16_length(values["EDUGRADE_POSTGRES_APP_PASSWORD"]) < 32,
         "PostgreSQL application password must be replaced and contain at least 32 characters"),
        (setting("POSTGRES_APP_USER") == setting("POSTGRES_USER"), "PostgreSQL migration and application users must be different"),
        (setting("POSTGRES_ADMIN_DSN") == setting("POSTGRES_DSN"), "PostgreSQL admin and application DSNs must be different"),
        (auth_dsn.search(setting("POSTGRES_ADMIN_DSN")), "PostgreSQL admin DSN is not production-safe"),
        (auth_dsn.search(setting("POSTGRES_DSN")), "PostgreSQL DSN is not production-safe"),
        (EXAMPLE_PASSWORD.search(setting("REDIS_PASSWORD")), "Redis example password must be replaced"),
        (not redis_tls_enabled, "Redis TLS must be enabled"),
        (setting("AUTH_LIMITER_FAIL_CLOSED") != "true", "authentication rate limiting must fail closed when Redis is degraded"),
        (not setting("INTERNAL_API_BASE_URL").startswith("https://"), "worker-to-API transport must use HTTPS"),
        *((not values[key].lower().startswith("https://"), f"{label} must use HTTPS") for key, label in SERVICE_URLS),
        (bool(setting("GRADING_MODEL_BASE_URL")) and not valid_model_endpoint(setting("GRADING_MODEL_BASE_URL"), values["EDUGRADE_ENV"]),
         "grading-agent-to-model transport must use HTTPS with a public address and no embedded credentials"),
        (setting("INTERNAL_TLS_PORT") == "0", "internal API TLS listener must be enabled"),
        *((not values.get(key, "").strip(), f"{key} must be configured for internal TLS")
          for key in ("EDUGRADE_INTERNAL_TLS_CERT_FILE", "EDUGRADE_INTERNAL_TLS_KEY_FILE")),
        ("edugrade-root" in setting("MINIO_ROOT_USER") or EXAMPLE_PASSWORD.search(setting("MINIO_ROOT_PASSWORD")),
         "MinIO Root example credentials must be replaced"),
        ("edugrade-app" in setting("MINIO_APP_ACCESS_KEY") or EXAMPLE_PASSWORD.search(setting("MINIO_APP_SECRET_KEY")),
         "MinIO application example credentials must be replaced"),
        (setting("MINIO_ROOT_USER") == setting("MINIO_APP_ACCESS_KEY") or setting("MINIO_ROOT_PASSWORD") == setting("MINIO_APP_SECRET_KEY"),
         "MinIO Root and application credentials must be different"),
        (setting("MINIO_USE_SSL") != "true", "MinIO TLS must be enabled"),
        (re.search(r"localhost|127\.0\.0\.1", setting("CORS_ALLOWED_ORIGINS")), "local CORS origins are not allowed"),
        (qdrant_configured and "change_me" in setting("QDRANT_API_KEY"), "Qdrant example API key must be replaced"),
        (EXAMPLE_TOKEN.search(setting("GRADING_AGENT_TOKEN")), "Grading Agent example token must be replaced"),
        (EXAMPLE_TOKEN.search(setting("MATH_VERIFY_TOKEN")), "math verification example token must be replaced"),
        (EXAMPLE_TOKEN.search(setting("GRADING_MODEL_API_KEY")), "grading model example API key must be replaced"),
        (EXAMPLE_TOKEN.search(setting("BARCODE_HMAC_KEYS")), "barcode example HMAC key must be replaced"),
        ("change_me" in setting("GRAFANA_ADMIN_PASSWORD") or setting("GRAFANA_ADMIN_PASSWORD") == "admin",
         "Grafana example password must be replaced"),
        (setting("INTERNAL_BIND_HOST") == "0.0.0.0", "internal service ports must not bind to 0.0.0.0 in production"),
    ]
    problems = [message for failed, message in rules if failed]
    required_images = RUNTIME_IMAGE_SETTINGS + BASE_IMAGE_SETTINGS
    if vector_enabled:
        required_images += ("EDUGRADE_QDRANT_IMAGE",)
    if student_enabled:
        required_images += ("EDUGRADE_STUDENT_PORTAL_IMAGE",)
    for key in required_images:
        if not IMAGE_DIGEST.fullmatch(values.get(key, "")):
            problems.append(f"{key} must be pinned to an immutable image digest")
    paper_image = values.get("EDUGRADE_PAPER_FORMULA_WORKER_IMAGE", "")
    if paper_image.strip() and not IMAGE_DIGEST.fullmatch(paper_image):
        problems.append("EDUGRADE_PAPER_FORMULA_WORKER_IMAGE must be empty or pinned to an immutable image digest")
    if problems:
        raise PreflightError("Production preflight rejected unsafe configuration: " + "; ".join(problems))


def check_settings(values, vector_requested):
    profiles = {profile.strip().lower() for profile in values["COMPOSE_PROFILES"].split(",")}
    # 在停写和迁移之前拒绝无法去重的多进程部署。凭据校验标记只能由覆盖文件预检生成。
    workers = values.get("EDUGRADE_GRADING_AGENT_WORKERS") or "1"
    if not re.fullmatch(r"[0-9]{1,2}", workers) or not 1 <= int(workers) <= 32:
        raise PreflightError("EDUGRADE_GRADING_AGENT_WORKERS must be in the range 1..32.")
    if int(workers) > 1 and values.get("_shared_grading_receipts") is not True:
        raise PreflightError("Multiple grading workers require compose.grading-receipts.yml and verified credentials.")
    # 分离后文档请求没有回退地址。启动前排除未启用的本机服务和误投评分端口的配置。
    document_url = values.get("EDUGRADE_DOCUMENT_AI_SERVICE_URL", "")
    if document_url:
        parsed = parse_http_url(document_url)
        if (not parsed or parsed.scheme != "https" or parsed.username is not None
                or parsed.query or parsed.fragment or parsed.path not in ("", "/")
                or document_url != document_url.strip()):
            raise PreflightError("EDUGRADE_DOCUMENT_AI_SERVICE_URL requires a direct HTTPS service URL without credentials.")
        if parsed.hostname == "document-ai-service" and (parsed.port != 8100 or not profiles & {"document-ai", "*"}):
            raise PreflightError("Local document-ai-service needs the document-ai profile and port 8100.")
        if parsed.hostname in ("grading-agent", "edugrade-grading-agent"):
            raise PreflightError("A dedicated document service cannot use the grading service endpoint.")
    if "document-ai" in profiles and document_url.rstrip("/") != "https://document-ai-service:8100":
        raise PreflightError("The document-ai profile requires EDUGRADE_DOCUMENT_AI_SERVICE_URL=https://document-ai-service:8100.")
    vector_enabled = vector_requested or bool(profiles & {"vector-search", "*"})
    student_enabled = bool(profiles & {"student-portal", "*"})
    # 外部 Qdrant 也需要鉴权密钥，仅启用本地 profile 时要求部署镜像。
    qdrant_configured = vector_enabled or bool(values.get("EDUGRADE_QDRANT_URL", "").strip())
    for key in REQUIRED_SETTINGS:
        if not values.get(key, "").strip():
            raise PreflightError(f"Required deployment setting is missing: {key}")
    check_global_model(values)
    # 空值沿用网关关闭 TLS 的默认值。其余拼写按 strconv.ParseBool 检查，避免通过预检后走明文。
    redis_tls = values.get("EDUGRADE_REDIS_TLS_ENABLED", "").strip(REDIS_TLS_WHITESPACE)
    redis_tls_enabled = redis_tls in ("1", "t", "T", "true", "True", "TRUE")
    if not redis_tls_enabled and redis_tls not in ("", "0", "f", "F", "false", "False", "FALSE"):
        raise PreflightError("EDUGRADE_REDIS_TLS_ENABLED must be a valid boolean.")
    check_proxy(values, student_enabled)
    try:
        check_model_credentials(values)
    except ModelCredentialError as error:
        raise PreflightError(str(error)) from None
    # 应用登录使用 NOINHERIT，租户连接器在每次连接时通过 SET ROLE 激活权限。
    if values["EDUGRADE_POSTGRES_TENANT_RLS"].lower() != "true":
        raise PreflightError("PostgreSQL tenant RLS must be enabled for the Compose application login. "
                             "Set EDUGRADE_POSTGRES_TENANT_RLS=true in the deployment env file before starting or upgrading.")
    try:
        manifest = json.loads(PROMPT_MANIFEST.read_text(encoding="utf-8-sig"))
    except (OSError, ValueError):
        raise PreflightError("Cannot read the governed prompt manifest.") from None
    prompt_version = manifest.get("prompt_version") if isinstance(manifest, dict) else None
    if not isinstance(prompt_version, str) or not prompt_version.strip():
        raise PreflightError("Governed prompt manifest is missing prompt_version.")
    if values["EDUGRADE_AI_PROMPT_VERSION"].lower() != prompt_version.lower():
        raise PreflightError("EDUGRADE_AI_PROMPT_VERSION does not match the governed prompt manifest version.")

    for key in ("EDUGRADE_GRADING_AGENT_TOKEN", "EDUGRADE_MATH_VERIFY_TOKEN"):
        if utf16_length(values[key]) < 32:
            raise PreflightError(f"{key} must contain at least 32 characters.")
    if values["EDUGRADE_GRADING_AGENT_TOKEN"].lower() == values["EDUGRADE_MATH_VERIFY_TOKEN"].lower():
        raise PreflightError("Grading Agent and math verification tokens must be different.")
    qdrant_key = values.get("EDUGRADE_QDRANT_API_KEY", "")
    if qdrant_configured and (not qdrant_key.strip() or utf16_length(qdrant_key) < 32):
        raise PreflightError("EDUGRADE_QDRANT_API_KEY must contain at least 32 characters.")
    # Compose 跨容器监听，不能使用单机明文回环例外。
    for key in SERVICE_TLS_SETTINGS:
        if not values.get(key, "").strip():
            raise PreflightError(f"{key} is required for cross-container TLS; follow the internal TLS upgrade steps in README.md.")
    for key, _ in SERVICE_URLS:
        url = parse_http_url(values[key])
        if not url or url.scheme != "https" or url.username or url.password is not None:
            raise PreflightError(f"{key} must use an HTTPS URL without embedded credentials for cross-container TLS.")

    environment = values["EDUGRADE_ENV"].lower()
    # 未知环境名采用生产级约束，不进入本地开发例外。
    if environment not in LOCAL_ENVIRONMENTS:
        check_production(values, vector_enabled, qdrant_configured, redis_tls_enabled, student_enabled)
        # 单进程重启也会失去进程内的去重记录。只信任预检核实过的实际挂载，不能用 env 字符串代替。
        if values.get("_shared_grading_receipts") is not True:
            raise PreflightError("Production grading requires compose.grading-receipts.yml and verified credentials.")
    elif any("change_me" in values[key].lower() for key in EXAMPLE_PASSWORD_SETTINGS):
        warn("Local example credentials are still configured. Use only on an isolated development host.")
    return environment, vector_enabled


def warn(message):
    print(f"WARNING: {message}", file=sys.stderr)


def docker_call(arguments, error=None, *, cwd=None, show_version=False):
    # config --quiet 仍可能向 stderr 写展开后的值。只显示两个版本查询的正常输出。
    try:
        result = subprocess.run(
            ["docker", *arguments], cwd=cwd, stdin=subprocess.DEVNULL,
            stdout=None if show_version else subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            check=False,
        )
    except OSError:
        if error is None:
            return False
        raise PreflightError(error) from None
    if result.returncode and error is not None:
        raise PreflightError(error)
    return result.returncode == 0


def compose_arguments(compose_path, env_path, overlays=()):
    arguments = ["compose", "--env-file", str(env_path), "-f", str(compose_path)]
    for overlay in overlays:
        arguments.extend(("-f", str(overlay)))
    return arguments


def render_compose_configuration(compose_path, env_path, overlays):
    # JSON 包含内联密钥。只保留在进程内，Docker 失败时也不输出原始正文。
    error = "Docker Compose configuration is invalid or could not be rendered."
    try:
        result = subprocess.run(
            ["docker", *compose_arguments(compose_path, env_path, overlays), "--profile", "*",
             "config", "--format", "json"],
            cwd=compose_path.parent, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
            encoding="utf-8", errors="replace", check=False,
        )
        if result.returncode:
            raise PreflightError(error)
        configuration = json.loads(result.stdout)
        services, secrets = configuration["services"], configuration.get("secrets", {})
        if not isinstance(services, dict) or not isinstance(secrets, dict):
            raise TypeError
    except (OSError, KeyError, TypeError, ValueError):
        raise PreflightError(error) from None
    return services, secrets


def check_compose_resources(services):
    # Compose 会从渲染结果移除值为 0 的限制。覆盖文件同样可能取消主部署的限制。
    # 覆盖文件额外添加的服务按自己的部署预算配置。
    for name in sorted(services.keys() & MAIN_COMPOSE_SERVICES):
        service = services[name]
        if service.get("container_name"):
            raise PreflightError(f"Compose service '{name}' must use project-scoped container names.")
        cpus = service.get("cpus")
        if type(cpus) not in (int, float) or not math.isfinite(cpus) or cpus <= 0:
            raise PreflightError(f"Compose service '{name}' must set a positive CPU limit (cpus).")
        memory = service.get("mem_limit")
        if not re.fullmatch(r"[1-9][0-9]*", str(memory)):
            raise PreflightError(f"Compose service '{name}' must set a positive memory limit (mem_limit).")


def check_docker(compose_path, env_path, values, vector_enabled, require_base_images, *, overlays=(), rendered_services=None):
    docker_call(("version", "--format", "Docker server {{.Server.Version}}"), "Docker daemon is not available.", show_version=True)
    docker_call(("compose", "version"), "Docker Compose is not available.", show_version=True)
    if compose_path == COMPOSE_ROOT / "docker-compose.yml":
        if rendered_services is None:
            rendered_services, _ = render_compose_configuration(compose_path, env_path, overlays)
        check_compose_resources(rendered_services)
    elif not overlays:
        # 自定义 Compose 文件继续按原入口执行语法预检，独立配置可以定义自己的资源约束。
        profiles = ("tools", "ocr", "quality", "processing", "observability")
        if vector_enabled:
            profiles += ("vector-search",)
        config = compose_arguments(compose_path, env_path)
        for profile in profiles:
            config.extend(("--profile", profile))
        docker_call((*config, "config", "--quiet"), "Docker Compose configuration is invalid.", cwd=compose_path.parent)

    images = {}
    for key in BASE_IMAGE_SETTINGS:
        image = values.get(key, "")
        if image.strip():
            images.setdefault(image, []).append(key)
    missing = []
    for image, keys in images.items():
        if not docker_call(("image", "inspect", "--", image)):
            # 镜像设置也可能误填凭据，诊断只给出对应的变量名。
            missing.extend(keys)
    if missing:
        message = ("Application base images are not cached: " + ", ".join(missing)
                   + ". Pull them, configure the EDUGRADE_*_IMAGE mirror variables, or import them with docker load.")
        if require_base_images:
            raise PreflightError(message)
        warn(message)


def add_cli_arguments(parser):
    parser.add_argument("--env-file", type=Path, default=COMPOSE_ROOT / ".env", help="部署 env 文件，显式相对路径从当前目录解析")
    parser.add_argument("--compose-file", type=Path, default=COMPOSE_ROOT / "docker-compose.yml", help="要检查的 Compose 文件")
    parser.add_argument("--compose-overlay", type=Path, action="append", default=[], help="按顺序叠加的 Compose 文件，可重复")
    parser.add_argument("--enable-vector-search", action="store_true", help="显式启用本地 vector-search profile")
    parser.add_argument("--require-application-base-images", action="store_true", help="缺少基础镜像缓存时报错")


def resolve_deployment_paths(arguments):
    paths = tuple(path.resolve(strict=True) for path in
                  (arguments.compose_file, arguments.env_file, *arguments.compose_overlay))
    if not all(path.is_file() for path in paths):
        raise OSError
    compose_path, env_path, *overlays = paths
    return compose_path, env_path, overlays


def run_cli(parser, arguments):
    try:
        compose_path, env_path, overlays = resolve_deployment_paths(arguments)
    except (OSError, RuntimeError):
        parser.exit(2, "Deployment Compose, overlay and env paths must name accessible files.\n")
    try:
        values = load_settings(env_path)
        services = None
        if overlays:
            services, secrets = render_compose_configuration(compose_path, env_path, overlays)
            values = effective_secret_settings(values, services, secrets, compose_path.parent)
        environment, vector_enabled = check_settings(values, arguments.enable_vector_search)
        check_docker(compose_path, env_path, values, vector_enabled, arguments.require_application_base_images,
                     overlays=overlays, rendered_services=services)
    except (PreflightError, ComposeSecretError) as error:
        parser.exit(1, f"{error}\n")
    if environment in LOCAL_ENVIRONMENTS or environment == "production":
        print(f"EduGrade deployment preflight passed for environment '{environment}'.")
    else:
        print("EduGrade deployment preflight passed for production-like environment.")

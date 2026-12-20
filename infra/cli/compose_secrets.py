"""按 Compose 渲染结果核对宿主机文件与服务所读路径的对应关系。"""

import re
from pathlib import Path, PurePosixPath


class ComposeSecretError(ValueError):
    """诊断仅包含设置名，避免输出文件位置及凭据。"""


REDIS_PASSWORD = "EDUGRADE_REDIS_PASSWORD"
REDIS_USERNAME = "EDUGRADE_REDIS_USERNAME"
CORE_SECRET_CONSUMERS = {
    "EDUGRADE_POSTGRES_DSN": ("api-gateway", "edugrade-worker"),
    "EDUGRADE_POSTGRES_ADMIN_DSN": ("db-migrate",),
    "EDUGRADE_POSTGRES_APP_PASSWORD": ("db-migrate",),
    "EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY": ("api-gateway", "edugrade-worker"),
    "EDUGRADE_BARCODE_HMAC_KEYS": ("api-gateway", "edugrade-worker"),
    "EDUGRADE_GRADING_AGENT_TOKEN": ("api-gateway", "edugrade-worker", "grading-agent"),
    "EDUGRADE_GRADING_MODEL_API_KEY": ("grading-agent",),
    "EDUGRADE_MATH_VERIFY_TOKEN": ("math-verification-worker", "ocr-worker", "math-recognition-worker"),
    REDIS_PASSWORD: ("redis", "api-gateway"),
}
STUDENT_GATEWAY_SECRET_KEYS = {
    "EDUGRADE_POSTGRES_DSN",
    "EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY",
    "EDUGRADE_BARCODE_HMAC_KEYS",
    "EDUGRADE_GRADING_AGENT_TOKEN",
    REDIS_PASSWORD,
}
WORKER_PASSWORD_CONSUMERS = {
    "EDUGRADE_OCR_WORKER_PASSWORD": ("ocr-worker", "math-recognition-worker", "paper-formula-worker"),
    "EDUGRADE_IMAGE_QUALITY_PASSWORD": ("image-quality-worker",),
    "EDUGRADE_PAGE_PROCESSING_PASSWORD": ("page-processing-worker",),
}
WORKER_SECRET_KEYS = {
    *WORKER_PASSWORD_CONSUMERS,
    "EDUGRADE_GRADING_AGENT_TOKEN",
    "EDUGRADE_GRADING_MODEL_API_KEY",
    "EDUGRADE_MATH_VERIFY_TOKEN",
}
MAX_SECRET_BYTES = 8192


def service_environment(services, name):
    definition = services.get(name)
    environment = definition.get("environment") if isinstance(definition, dict) else None
    return environment if isinstance(environment, dict) else {}


def secret_source(service, secrets, container_path):
    for grant in service.get("secrets", ()):
        if isinstance(grant, str):
            source = target = grant
        elif isinstance(grant, dict):
            source = grant.get("source")
            target = grant.get("target") or source
        else:
            continue
        if isinstance(target, str) and not target.startswith("/"):
            target = str(PurePosixPath("/run/secrets") / target)
        if target == container_path:
            definition = secrets.get(source)
            path = definition.get("file") if isinstance(definition, dict) else None
            return path if isinstance(path, str) and path else None
    return None


def read_service_secret(key, service, environment, secrets, compose_directory):
    setting = f"{key}_FILE"
    inline = environment.get(key) or ""
    container_path = (environment.get(setting) or "").strip()
    if not container_path:
        return inline, False
    # Python Worker 和 Redis 启动脚本拒绝任何非空内联字符串。
    configured_inline = inline if key in WORKER_SECRET_KEYS or key == REDIS_PASSWORD else inline.strip()
    if configured_inline:
        raise ComposeSecretError(f"{key} and {setting} cannot both be set.")
    source = secret_source(service, secrets, container_path)
    if source is None:
        raise ComposeSecretError(f"{setting} must point to a file-backed secret mounted on its service.")
    try:
        path = compose_directory / Path(source)
        if not path.is_file():
            raise OSError
        with path.open("rb") as stream:
            raw = stream.read(MAX_SECRET_BYTES + 1)
        secret = raw.decode("utf-8").rstrip("\r\n")
    except (OSError, UnicodeError, ValueError):
        raise ComposeSecretError(f"Cannot read the UTF-8 Compose secret for {setting}.") from None
    if (len(raw) > MAX_SECRET_BYTES or not secret.strip() or "\ufeff" in secret
            or any(ord(character) < 32 for character in secret)
            or (key == REDIS_PASSWORD and "\x7f" in secret)
            or (key in WORKER_SECRET_KEYS and any(character.isspace() for character in secret))):
        raise ComposeSecretError(f"{setting} must contain one non-empty credential of at most {MAX_SECRET_BYTES} bytes.")
    return secret, True


def validate_grading_receipts(services, secrets, compose_directory, redis_password):
    # 必须检查实际挂载，不能根据宿主机上的路径变量推断两个服务读到了同一份文件。
    password_key = "EDUGRADE_GRADING_RECEIPT_REDIS_PASSWORD"
    cipher_key = "EDUGRADE_GRADING_RECEIPT_KEY"
    grading = service_environment(services, "grading-agent")
    redis = service_environment(services, "redis")
    if not any(key.startswith("EDUGRADE_GRADING_RECEIPT_") for env in (grading, redis) for key in env):
        return False
    if (redis.get("EDUGRADE_REDIS_TLS_ENABLED") not in {"1", "t", "T", "true", "True", "TRUE"}
            or grading.get("EDUGRADE_GRADING_RECEIPT_REDIS_HOST") != "redis"
            or not grading.get("EDUGRADE_GRADING_RECEIPT_REDIS_CA_FILE")):
        raise ComposeSecretError("Shared grading receipts require Redis TLS and the grading CA mount.")
    if redis.get(REDIS_USERNAME) == "edugrade-grading":
        raise ComposeSecretError("Redis application and grading accounts must be separate.")
    credentials = []
    for service, key in (("redis", password_key), ("grading-agent", password_key), ("grading-agent", cipher_key)):
        secret, mounted = read_service_secret(key, services.get(service, {}), service_environment(services, service),
                                             secrets, compose_directory)
        if not mounted or not re.fullmatch(r"[a-fA-F0-9]{64}", secret):
            raise ComposeSecretError(f"{key} requires a mounted 64-digit hexadecimal secret.")
        credentials.append(secret)
    server_password, client_password, cipher = credentials
    if server_password != client_password:
        raise ComposeSecretError("Redis and grading service must receive the same grading account password.")
    if len({cipher.lower(), server_password.lower(), redis_password.lower()}) != 3:
        raise ComposeSecretError("Grading receipt encryption key and Redis passwords must be distinct.")
    return True


def effective_secret_settings(values, services, secrets, compose_directory):
    effective = values.copy()
    # 对文件模式使用实际挂载内容校验强度和独立性，避免检查到已经被覆盖的内联值。
    for key, consumers in (CORE_SECRET_CONSUMERS | WORKER_PASSWORD_CONSUMERS).items():
        # 只在渲染包含独立学生网关时检查它；未启动此 profile 的历史部署继续使用原凭据范围。
        if "student-api-gateway" in services and key in STUDENT_GATEWAY_SECRET_KEYS:
            consumers = (*consumers, "student-api-gateway")
        if "document-ai-service" in services and "grading-agent" in consumers:
            consumers = (*consumers, "document-ai-service")
        environments = {name: service_environment(services, name) for name in consumers}
        if not any(environment.get(f"{key}_FILE") for environment in environments.values()):
            continue
        resolved = {
            read_service_secret(key, services.get(name, {}), environment, secrets, compose_directory)
            for name, environment in environments.items()
        }
        if not all(from_file for _, from_file in resolved):
            raise ComposeSecretError(f"All services that use {key} must read the credential from a mounted file.")
        if len(resolved) != 1:
            raise ComposeSecretError(f"All services that use {key} must receive the same credential.")
        effective[key], _ = resolved.pop()
        if key == REDIS_PASSWORD:
            # Redis 写入 ACL 的应用用户必须与网关用来认证的名字逐字一致。
            usernames = {environment.get(REDIS_USERNAME) for environment in environments.values()}
            username = usernames.pop()
            if (usernames or not isinstance(username, str) or username == "default"
                    or not re.fullmatch(r"[A-Za-z0-9._-]+", username)):
                raise ComposeSecretError(f"Redis and API gateways must use the same valid {REDIS_USERNAME}.")
            effective[REDIS_USERNAME] = username
    grading = service_environment(services, "grading-agent")
    # 评分容器若被覆盖为开发环境，会在正式部署中放开本地回执等开发例外。
    if ("EDUGRADE_ENV" in grading
            and str(grading["EDUGRADE_ENV"]).strip().lower() != values.get("EDUGRADE_ENV", "").strip().lower()):
        raise ComposeSecretError("Grading service EDUGRADE_ENV must match the deployment environment.")
    for field in ("EDUGRADE_GRADING_MODEL_BASE_URL", "EDUGRADE_GRADING_MODEL_NAME", "EDUGRADE_GRADING_AGENT_WORKERS"):
        if field in grading:
            effective[field] = grading[field]
    if "EDUGRADE_GRADING_MODEL_VERSION" in grading:
        effective["EDUGRADE_AI_MODEL_VERSION"] = grading["EDUGRADE_GRADING_MODEL_VERSION"]
    effective["_shared_grading_receipts"] = validate_grading_receipts(
        services, secrets, compose_directory, effective.get(REDIS_PASSWORD, ""))
    return effective

"""在已完成初始化的本地部署中启动 OCR 和必要的控制服务。"""

import argparse
import runpy
import ssl
import subprocess
from pathlib import Path

import compose_preflight as preflight
import deployment_init as deployment
from compose_secrets import (
    ComposeSecretError,
    effective_secret_settings,
    service_environment,
)


def start_existing_controls(compose, *services):
    # 沿用现有容器的模型模式、挂载和副本。重新创建控制服务可能读回 .env 中停用的模型。
    compose.run("--profile", "*", "start", "--wait", "--wait-timeout", "180", *services,
                error="Cannot start existing " + ", ".join(services) + ".")


def start_ocr(args, tls, compose_file, env_file, overlays):
    settings = preflight.load_settings(env_file)
    if settings.get("EDUGRADE_ENV", "").lower() not in preflight.LOCAL_ENVIRONMENTS:
        raise deployment.InitError("Fast OCR startup requires an initialized local deployment.")
    try:
        tls["prepare_tls"](env_file, compose_file.parent, tls["openssl_executable"](args.openssl))
    except (OSError, ValueError, ssl.SSLError, subprocess.CalledProcessError) as error:
        raise deployment.InitError(f"Internal TLS validation failed: {error}") from None

    compose = deployment.Compose(compose_file, env_file, overlays)
    _, services = compose.configuration()
    if overlays:
        settings = effective_secret_settings(settings, services, compose.secrets, compose.directory)
    environment, vector = preflight.check_settings(settings, False)
    preflight.check_docker(compose_file, env_file, settings, vector, False,
                           overlays=overlays, rendered_services=services)

    api = service_environment(services, "api-gateway")
    if (api.get("EDUGRADE_ENV") or environment).lower() not in preflight.LOCAL_ENVIRONMENTS:
        raise deployment.InitError("Fast OCR startup requires a local API container.")
    document_url = (api.get("EDUGRADE_DOCUMENT_AI_SERVICE_URL") or "").rstrip("/")
    worker_document_url = (service_environment(services, "edugrade-worker").get("EDUGRADE_DOCUMENT_AI_SERVICE_URL") or "").rstrip("/")
    if document_url != worker_document_url or document_url != settings.get("EDUGRADE_DOCUMENT_AI_SERVICE_URL", "").rstrip("/"):
        raise deployment.InitError("Document service settings differ between the deployment file and rendered clients.")
    grading_url = (api.get("EDUGRADE_AI_SERVICE_URL") or "").rstrip("/")
    controls = ["postgres", "redis", "minio"]
    ocr = services.get("ocr-worker")
    if ocr is None:
        raise deployment.InitError("The deployment does not define an OCR Worker.")
    if "math-verification-worker" in ocr.get("depends_on", {}):
        controls.append("math-verification-worker")
    if grading_url in {"https://grading-agent:8100", "https://edugrade-grading-agent:8100"}:
        controls.append("grading-agent")
    if document_url == "https://document-ai-service:8100":
        controls.append("document-ai-service")

    accounts, _ = deployment.worker_configuration(compose, services, ("ocr-worker",))
    api_url = deployment.local_url(settings, "EDUGRADE_API_PORT", "8080")
    missing = [service for service in (*controls, "edugrade-worker", "api-gateway")
               if not compose.container_ids(service, "--all")]
    if missing:
        raise deployment.InitError("Required control containers must be created by full init: " + ", ".join(missing))
    replicas = compose.container_ids("ocr-worker", "--all")
    scale = ("--scale", f"ocr-worker={len(replicas)}") if replicas else ()
    if args.build:
        compose.run("--profile", "ocr", "build", "ocr-worker", error="Cannot build the OCR Worker image.")
    start_existing_controls(compose, *controls)
    start_existing_controls(compose, "edugrade-worker")
    start_existing_controls(compose, "api-gateway")
    # 只验证已存在的 OCR 账号与角色。登录失败时交给正式 init，避免启动无法领任务的 Worker。
    deployment.verify_worker_logins(api_url, accounts)
    deployment.start_services(compose, ("ocr-worker",), "--no-deps", "--no-build", "--pull", "never",
                              "--wait", "--wait-timeout", "180", *scale, profile="ocr")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--env-file", type=Path, default=preflight.COMPOSE_ROOT / ".env", help="已有部署的 env 文件")
    parser.add_argument("--compose-file", type=Path, default=preflight.COMPOSE_ROOT / "docker-compose.yml")
    parser.add_argument("--compose-overlay", type=Path, action="append", default=[], help="按启动顺序重复指定覆盖文件")
    parser.add_argument("--build", action="store_true", help="仅构建 OCR Worker 镜像")
    parser.add_argument("--openssl", default="")
    args = parser.parse_args()
    try:
        compose_file, env_file, overlays = preflight.resolve_deployment_paths(args)
    except (OSError, RuntimeError):
        parser.exit(2, "Fast OCR startup requires an existing deployment env and Compose files. Run full init first.\n")
    tls = runpy.run_path(str(preflight.COMPOSE_ROOT / "scripts/ensure-internal-tls.py"))
    try:
        start_ocr(args, tls, compose_file, env_file, overlays)
    except (ComposeSecretError, deployment.InitError, preflight.PreflightError) as error:
        parser.exit(1, f"{error}\nFast OCR startup requires full init to have completed.\n")


if __name__ == "__main__":
    main()

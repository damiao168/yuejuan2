"""首次初始化或升级 Compose 部署，保留原有写入服务停机与恢复顺序。"""

import json
import os
import re
import subprocess
import time
from http.client import HTTPException
from urllib import request

import compose_preflight as preflight
import deployment_smoke as smoke
from compose_secrets import (
    ComposeSecretError,
    effective_secret_settings,
    read_service_secret,
    service_environment,
)

WORKER_PROFILES = {
    "math": ("math-verification-worker",),
    "ocr": ("ocr-worker", "math-recognition-worker", "paper-formula-worker"),
    "quality": ("image-quality-worker",),
    "processing": ("page-processing-worker",),
}
ANSWER_SHEET_WORKERS = (*WORKER_PROFILES["ocr"], *WORKER_PROFILES["quality"], *WORKER_PROFILES["processing"])
OPTIONAL_WORKERS = (*WORKER_PROFILES["math"], *ANSWER_SHEET_WORKERS)
CORE_SERVICES = ("grading-agent", "edugrade-worker", "api-gateway", "web-admin", "nginx")
STUDENT_GATEWAY = "student-api-gateway"
STUDENT_SERVICES = (STUDENT_GATEWAY, "student-portal", "student-edge")
WORKER_ACCOUNTS = {
    "ocr": ("EDUGRADE_OCR_WORKER", "ocr_worker"),
    "quality": ("EDUGRADE_IMAGE_QUALITY", "image_quality_worker"),
    "processing": ("EDUGRADE_PAGE_PROCESSING", "page_processing_worker"),
}
CONTAINER_ID = re.compile(r"[a-f0-9]{12,64}")
PROJECT_NAME = re.compile(r"[a-z0-9][a-z0-9_-]*")
SCHEMA_VERSION = re.compile(r"[0-9]{6}")
ONEOFF_FORMAT = '{{.Id}}|{{index .Config.Labels "com.docker.compose.oneoff"}}'
READINESS_FORMAT = "{{.State.Status}}|{{if .State.Health}}{{.State.Health.Status}}{{end}}"


class InitError(ValueError):
    """只携带不含配置值和原始子进程输出的诊断。"""


class Compose:
    def __init__(self, compose_file, env_file, overlays=()):
        self.directory = compose_file.parent
        self.prefix = preflight.compose_arguments(compose_file, env_file, overlays)
        self.secrets = {}
        # 网关常驻容器的 Compose 配置也支持该变量，所以用空值覆盖文件中的默认值。
        self.environment = {**os.environ, "EDUGRADE_BOOTSTRAP_PASSWORD": ""}

    def docker(self, *arguments, error, capture=False, environment=None, input_data=None):
        # Compose 错误、构建和一次性任务的输出都可能包含展开的配置或凭据。
        input_options = {"stdin": subprocess.DEVNULL} if input_data is None else {"input": input_data}
        try:
            result = subprocess.run(
                ["docker", *arguments], cwd=self.directory, env=self.environment if environment is None else environment,
                stdout=subprocess.PIPE if capture else subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                encoding="utf-8", errors="replace", check=False, **input_options,
            )
        except (OSError, ValueError):
            raise InitError(error) from None
        if result.returncode:
            raise InitError(error)
        return result.stdout

    def run(self, *arguments, **options):
        return self.docker(*self.prefix, *arguments, **options)

    def configuration(self):
        error = "Cannot determine the deployment project and services from Compose."
        output = self.run("--profile", "*", "config", "--format", "json", error=error, capture=True)
        try:
            config = json.loads(output)
            project, services = config["name"], config["services"]
            secrets = config.get("secrets", {})
            if not PROJECT_NAME.fullmatch(project) or not isinstance(services, dict) or not isinstance(secrets, dict):
                raise ValueError
        except (KeyError, TypeError, ValueError):
            raise InitError(error) from None
        # 后续 Compose 操作和旧容器查找使用同一个已解析的项目名。
        self.prefix.extend(("--project-name", project))
        self.secrets = secrets
        return project, services

    def container_ids(self, service, *filters):
        error = f"Cannot determine containers for {service}."
        output = self.run("--profile", "*", "ps", "-q", *filters, service, error=error, capture=True)
        ids = output.splitlines()
        if any(not CONTAINER_ID.fullmatch(container_id) for container_id in ids):
            raise InitError(error)
        if not ids:
            return ids
        # --all 会返回中断后留下的 compose run 容器。副本统计和健康检查只使用常驻服务。
        error = f"Cannot determine replica labels for {service}."
        labels = self.docker("inspect", "--format", ONEOFF_FORMAT, *ids, error=error, capture=True).splitlines()
        replicas = []
        if len(ids) != len(labels):
            raise InitError(error)
        for container_id, label in zip(ids, labels):
            listed_id, separator, oneoff = label.partition("|")
            if not separator or not CONTAINER_ID.fullmatch(listed_id) or not listed_id.startswith(container_id):
                raise InitError(error)
            if oneoff.lower() != "true":
                replicas.append(listed_id)
        return replicas

    def wait(self, service, expected=1, timeout=180):
        deadline = time.monotonic() + timeout
        while True:
            ids = self.container_ids(service, "--all")
            ready = 0
            for container_id in ids:
                try:
                    state = self.docker("inspect", "--format", READINESS_FORMAT, container_id, capture=True,
                                        error=f"Cannot inspect {service} readiness.")
                except InitError:
                    # 容器在 ps 与 inspect 之间可能被替换，下一轮重新读取副本列表。
                    continue
                status, _, health = state.strip().partition("|")
                if status in {"exited", "dead"} or health == "unhealthy":
                    raise InitError(f"{service} replica {container_id} failed readiness.")
                if status == "running" and health in {"", "healthy"}:
                    ready += 1
            if ready >= expected and ready == len(ids):
                print(f"{service} ready ({ready}).", flush=True)
                return
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise InitError(f"Timed out waiting for {service}.")
            time.sleep(min(3, remaining))


def selected_workers(profiles, arguments):
    requested_profiles = profiles | {name for name in WORKER_PROFILES if getattr(arguments, f"enable_{name}", False)}
    if arguments.enable_math_verification:
        requested_profiles.add("math")
    if "*" in profiles:
        requested_profiles.update(WORKER_PROFILES)
    if "ocr" in requested_profiles:
        requested_profiles.add("math")
    services = {service for profile in requested_profiles for service in WORKER_PROFILES.get(profile, ())}
    if arguments.disable_answer_sheet_workers and services.intersection(ANSWER_SHEET_WORKERS):
        raise InitError("Disabled answer-sheet processing conflicts with the selected Worker profiles.")
    return services


def worker_configuration(compose, services, workers):
    # 使用实际注入容器的值，Compose 的引号、变量替换和宿主覆盖不能由简单的 env 读取器代替。
    accounts = {}
    file_passwords = set()
    for profile, (prefix, _) in WORKER_ACCOUNTS.items():
        for name in workers:
            if name not in WORKER_PROFILES[profile]:
                continue
            environment = service_environment(services, name)
            credentials = {}
            for suffix in ("TENANT_CODE", "USERNAME"):
                key = f"{prefix}_{suffix}"
                value = environment.get(key)
                if not isinstance(value, str) or not value.strip():
                    raise InitError(f"{profile} requires a non-empty {key} in the deployment configuration.")
                credentials[key] = value
            key = f"{prefix}_PASSWORD"
            password, from_file = read_service_secret(key, services[name], environment, compose.secrets, compose.directory)
            if not isinstance(password, str) or not password.strip():
                raise InitError(f"{profile} requires a non-empty {key} in the deployment configuration.")
            credentials[key] = password
            if from_file:
                file_passwords.add(key)
            if profile in accounts and accounts[profile] != credentials:
                raise InitError(f"All {profile} services must use the same restricted Worker account.")
            accounts[profile] = credentials
    return accounts, file_passwords


def check_images(compose, services, subjective_enabled, student_enabled):
    images = {}
    checked_services = ("db-migrate", "api-gateway", "edugrade-worker")
    if student_enabled:
        checked_services += ("student-api-gateway", "student-portal")
    for service in checked_services:
        definition = services.get(service)
        image = definition.get("image") if isinstance(definition, dict) else None
        if not isinstance(image, str) or not re.fullmatch(r"[^-\s][^\s]*", image):
            raise InitError(f"Compose must resolve a local image for {service} before migration.")
        images[service] = image

    # 这些容器只运行镜像内的入口，不读取部署挂载、网络或凭据；缺少本地镜像就停止。
    probe = ("run", "--rm", "--pull=never", "--network", "none", "--entrypoint")
    migration_error = ("The local db-migrate image must report one embedded schema version before stopping services. "
                       "Build or load the matching release.")
    version = compose.docker(*probe, "db-migrate", images["db-migrate"], "--schema-version",
                             error=migration_error, capture=True).splitlines()
    if len(version) != 1 or not SCHEMA_VERSION.fullmatch(version[0]):
        raise InitError(migration_error)
    schema = version[0]
    for service in ("api-gateway", "edugrade-worker"):
        compose.docker(*probe, service, images[service], "--check-schema-version", schema,
                       error=f"The local {service} image does not accept schema {schema} before stopping services. "
                             "Build or load the matching release.")
    if student_enabled:
        # 默认共用管理网关镜像。覆盖文件若换了学生网关镜像，也要在停写前核对迁移兼容性。
        if images["student-api-gateway"] != images["api-gateway"]:
            compose.docker(*probe, "api-gateway", images["student-api-gateway"], "--check-schema-version", schema,
                           error=f"The local student-api-gateway image does not accept schema {schema} before stopping services.")
        compose.docker("image", "inspect", "--", images["student-portal"],
                       error="The student-portal image is not available. Build or load the matching release before running init.")
    if subjective_enabled:
        compose.docker(*probe, "edugrade-worker", images["edugrade-worker"], "--check-subjective-worker-cutover",
                       error="The matching API image must include the standalone subjective grader. "
                             "Build or load it before stopping services.")
    print(f"Migration schema {schema} is compatible with the local API and Worker images.", flush=True)


def running_service_ids(compose, project, service, *, error):
    ids = compose.docker(
        "ps", "--quiet", "--no-trunc", "--filter", f"label=com.docker.compose.project={project}",
        "--filter", f"label=com.docker.compose.service={service}", capture=True, error=error,
    ).splitlines()
    if any(not re.fullmatch(r"[a-f0-9]{64}", container_id) for container_id in ids):
        raise InitError(error)
    return ids


def stop_retired_worker(compose, project):
    # 新清单没有旧服务，只能用当前项目和服务的精确标签查找。保留旧镜像和数据以便按旧版本恢复。
    ids = running_service_ids(compose, project, "subjective-grading-worker",
                              error="Could not list the retired subjective grader containers.")
    if ids:
        compose.docker("stop", *ids, error="Could not stop all retired subjective grader containers.")


def verify_worker_logins(api_url, accounts):
    # 这一步只接受本机网关。凭据不能跟随宿主机上配置的 HTTP 代理。
    opener = smoke.probe_opener(api_url)
    for profile, credentials in accounts.items():
        prefix, role = WORKER_ACCOUNTS[profile]
        payload = {key: credentials[f"{prefix}_{key.upper()}"] for key in ("tenant_code", "username", "password")}
        payload.update(client_type="service", device_name="Local deployment connection check")
        login = request.Request(api_url + "/api/v1/auth/token", method="POST",
                                data=json.dumps(payload).encode("utf-8"), headers={"Content-Type": "application/json"})
        try:
            with opener.open(login, timeout=20) as response:
                authenticated = json.load(response)
            token = authenticated["access_token"]
            if not isinstance(token, str) or not token:
                raise ValueError
            logout = request.Request(api_url + "/api/v1/auth/logout", method="POST", data=b"{}",
                                     headers={"Authorization": "Bearer " + token, "Content-Type": "application/json"})
            smoke.query(opener, "Worker logout", logout)
            if authenticated["user"]["roles"] != [role]:
                raise ValueError
        except (KeyError, TypeError, OSError, ValueError, HTTPException):
            raise InitError(f"{profile} service login verification failed; worker was not started. "
                            "Existing account credentials were preserved.") from None


def provision_workers(compose, api_url, accounts, file_passwords):
    credentials = {"EDUGRADE_PROVISION_WORKERS": ",".join(accounts)}
    for account in accounts.values():
        credentials.update(account)
    # 文件密码通过标准输入传给一次性任务，容器环境和 Docker 命令行只含非文件配置。
    passwords = {key: credentials.pop(key) for key in file_passwords}
    terminal = ["-T"] if passwords else []
    command = ["--passwords-stdin"] if passwords else []
    input_data = json.dumps(passwords, ensure_ascii=False) if passwords else None
    options = [argument for key in credentials for argument in ("-e", key)]
    compose.run("run", "--rm", "--no-deps", *terminal, *options, "api-gateway", "provision-local-workers", *command,
                error="Local Worker account provisioning failed.", environment={**compose.environment, **credentials},
                input_data=input_data)
    verify_worker_logins(api_url, accounts)


def local_url(settings, key, default):
    port = settings.get(key, "").strip() or default
    if not re.fullmatch(r"[0-9]{1,5}", port) or not 1 <= int(port) <= 65535:
        raise InitError(f"{key} must be a TCP port between 1 and 65535.")
    return f"http://127.0.0.1:{port}"


def start_services(compose, services, *options, profile=None):
    prefix = ("--profile", profile) if profile else ()
    compose.run(*prefix, "up", "-d", *options, *services, error="Cannot start " + ", ".join(services) + ".")


def initialize(args, tls, compose_file, env_file, overlays=()):
    settings = preflight.load_settings(env_file)
    profiles = {profile.strip().lower() for profile in settings["COMPOSE_PROFILES"].split(",")}
    requested = selected_workers(profiles, args)
    student_enabled = bool(profiles & {"student-portal", "*"})
    bootstrap_password = os.environ.get("EDUGRADE_BOOTSTRAP_PASSWORD", "")
    if args.bootstrap_admin and not bootstrap_password.strip():
        raise InitError("Set EDUGRADE_BOOTSTRAP_PASSWORD in the current shell before using --bootstrap-admin.")
    try:
        tls["prepare_tls"](env_file, compose_file.parent, tls["openssl_executable"](args.openssl), True)
    except (ValueError, OSError, subprocess.CalledProcessError) as error:
        raise InitError(f"Internal TLS preparation failed: {error}") from None
    compose = Compose(compose_file, env_file, overlays)
    configured = None
    if overlays:
        configured = compose.configuration()
        settings = effective_secret_settings(settings, configured[1], compose.secrets, compose.directory)
    environment, vector = preflight.check_settings(settings, args.enable_vector_search)
    preflight.check_docker(compose_file, env_file, settings, vector, args.require_application_base_images,
                          overlays=overlays, rendered_services=configured[1] if configured is not None else None)

    project, services = configured if configured is not None else compose.configuration()
    student_shutdown = tuple(service for service in reversed(STUDENT_SERVICES) if service in services)
    if student_enabled and len(student_shutdown) != len(STUDENT_SERVICES):
        raise InitError("The student-portal profile requires the student gateway, portal and edge in Compose.")
    grading = service_environment(services, "edugrade-worker").get("EDUGRADE_AI_GRADING_ENABLED")
    if not isinstance(grading, str) or not re.fullmatch(r"(?:1|t|T|true|True|TRUE|0|f|F|false|False|FALSE)", grading.strip()):
        raise InitError("EDUGRADE_AI_GRADING_ENABLED must be a valid boolean.")
    subjective = grading.strip().lower() in {"1", "t", "true"}
    if args.enable_subjective_grading or "subjective-grading" in profiles:
        preflight.warn("The old subjective Worker option is retired. Set EDUGRADE_AI_GRADING_ENABLED to control the Go subjective grader.")

    running = set(compose.run("--profile", "*", "ps", "--services", "--status", "running", capture=True,
                              error="Cannot determine running services before migration.").splitlines())
    if running.intersection(STUDENT_SERVICES).difference(student_shutdown):
        raise InitError("Compose is missing running student services. Use the original deployment configuration for migration.")
    if not args.disable_answer_sheet_workers and running.intersection({"ocr-worker", "math-recognition-worker"}):
        requested.add("math-verification-worker")
    workers = [service for service in OPTIONAL_WORKERS if service in requested or service in running]
    if args.disable_answer_sheet_workers:
        workers = [service for service in workers if service not in ANSWER_SHEET_WORKERS]
    worker_counts = {service: max(1, len(compose.container_ids(service, "--status", "running"))) for service in workers}
    background_count = max(1, len(compose.container_ids("edugrade-worker", "--all")))
    core_counts = {"edugrade-worker": background_count}
    if student_enabled:
        core_counts["student-api-gateway"] = max(1, len(compose.container_ids("student-api-gateway", "--all")))
    accounts, file_passwords = worker_configuration(compose, services, workers)
    api_settings = service_environment(services, "api-gateway")
    if (api_settings.get("EDUGRADE_ENV") or environment).lower() not in preflight.LOCAL_ENVIRONMENTS:
        accounts = {}
    api_url = local_url(settings, "EDUGRADE_API_PORT", "8080") if accounts or not args.skip_smoke else None
    public_url = local_url(settings, "EDUGRADE_NGINX_HTTP_PORT", "8088") if not args.skip_smoke else None

    build_workers = [service for service in workers if service not in {"math-recognition-worker", "paper-formula-worker"}]
    if any(service in workers for service in WORKER_PROFILES["ocr"]) and "ocr-worker" not in build_workers:
        build_workers.append("ocr-worker")
    build = [] if args.skip_build else ["grading-agent", "api-gateway", "web-admin", "db-migrate"]
    if student_enabled and not args.skip_build:
        build.append("student-portal")
    if not args.skip_build or args.build_workers:
        build.extend(build_workers)
    # 构建和入口检查都在停写前。失败时保持旧应用容器运行。
    if build:
        print("Building application images: " + ", ".join(build), flush=True)
        compose.run("--profile", "*", "build", *build, error="Cannot build deployment images.")
    check_images(compose, services, subjective, student_enabled)

    data_services = ("postgres", "redis", "minio")
    start_services(compose, data_services)
    for service in data_services:
        compose.wait(service)
    if vector:
        start_services(compose, ("qdrant",), profile="vector-search")
        compose.wait("qdrant")

    # 有破坏性迁移时不能让旧应用继续写入。任一步停止失败都不进入迁移。
    try:
        # profile 已关闭时也要停止旧学生网关，独立域的登录和改密同样写入共享数据库。
        compose.run("--profile", "*", "stop", *student_shutdown, "api-gateway", "edugrade-worker", "grading-agent", "document-ai-service", *OPTIONAL_WORKERS,
                    error="Cannot stop all application writers. Database migration did not start.")
        stop_retired_worker(compose, project)
        # 用项目标签复查停写。停止 Compose 服务后，同一项目的一次性学生网关仍可能写入。
        if running_service_ids(compose, project, STUDENT_GATEWAY, error="Could not confirm student gateway shutdown."):
            raise InitError("student-api-gateway containers are still running. Database migration did not start.")
        migration = ["--profile", "tools", "run", "--rm", "--pull", "never"]
        if args.migration_baseline_version:
            migration.extend(("-e", f"EDUGRADE_MIGRATION_BASELINE_VERSION={args.migration_baseline_version}"))
        print("Running database migration.", flush=True)
        compose.run(*migration, "db-migrate", error="Database migration failed.")
        compose.run("--profile", "tools", "run", "--rm", "minio-init", error="MinIO initialization failed.")

        scale = ("--scale", f"edugrade-worker={background_count}")
        # 分离部署时和评分服务复用镜像，单独启动并等待就绪，避免初次解析请求投向未启动的进程。
        local_documents = settings.get("EDUGRADE_DOCUMENT_AI_SERVICE_URL", "").rstrip("/") == "https://document-ai-service:8100"
        core = ("document-ai-service", *CORE_SERVICES) if local_documents else CORE_SERVICES
        if student_enabled:
            core = (*core, *STUDENT_SERVICES)
        core_scale = [option for service, count in core_counts.items() for option in ("--scale", f"{service}={count}")]
        start_services(compose, core, "--no-build", *core_scale)
        for service in core:
            compose.wait(service, core_counts.get(service, 1), timeout=300)

        if args.bootstrap_admin:
            compose.run("run", "--rm", "--no-deps", "-e", "EDUGRADE_BOOTSTRAP_PASSWORD", "api-gateway", "bootstrap-admin",
                        error="Platform administrator bootstrap failed.",
                        environment={**compose.environment, "EDUGRADE_BOOTSTRAP_PASSWORD": bootstrap_password})
        if accounts:
            provision_workers(compose, api_url, accounts, file_passwords)
        if workers:
            replicas = [argument for service, count in worker_counts.items() for argument in ("--scale", f"{service}={count}")]
            start_services(compose, (*workers, "edugrade-worker"), "--no-build", *scale, *replicas, profile="*")
            for service, count in worker_counts.items():
                compose.wait(service, count)
        if args.enable_observability:
            start_services(compose, ("prometheus", "grafana"), profile="observability")
            for service in ("prometheus", "grafana"):
                compose.wait(service)
        if not args.skip_smoke:
            cookie = api_settings.get("EDUGRADE_SESSION_COOKIE_NAME", settings.get("EDUGRADE_SESSION_COOKIE_NAME", ""))
            smoke.run_smoke(api_url, public_url, False, {**os.environ, "EDUGRADE_SESSION_COOKIE_NAME": cookie or ""})
        compose.run("ps", error="Cannot read deployment status.")
    except (InitError, smoke.SmokeError, KeyboardInterrupt):
        # 停止命令可能只完成一部分。迁移结果不明或结构已变化时不能自动重启旧镜像。
        preflight.warn("Upgrade failed after application shutdown began. Correct the matching release and rerun, "
                       "or restore the verified pre-upgrade backup before starting the old release.")
        raise
    if subjective:
        print("Subjective grading queue uses the Go Worker.")
    print("EduGrade private deployment initialized.")


def add_cli_arguments(parser):
    preflight.add_cli_arguments(parser)
    parser.add_argument("--skip-build", action="store_true")
    parser.add_argument("--build-workers", action="store_true")
    parser.add_argument("--skip-smoke", action="store_true")
    parser.add_argument("--bootstrap-admin", action="store_true")
    parser.add_argument("--migration-baseline-version", choices=("000020",))
    parser.add_argument("--enable-ocr", action="store_true")
    parser.add_argument("--enable-quality", action="store_true")
    parser.add_argument("--enable-processing", action="store_true")
    parser.add_argument("--enable-subjective-grading", action="store_true")
    parser.add_argument("--enable-math-verification", action="store_true")
    parser.add_argument("--disable-answer-sheet-workers", action="store_true")
    parser.add_argument("--enable-observability", action="store_true")
    parser.add_argument("--openssl", default="")


def run_cli(parser, args, tls):
    try:
        compose_file, env_file, overlays = preflight.resolve_deployment_paths(args)
    except (OSError, RuntimeError):
        parser.exit(2, "Deployment Compose, overlay and env paths must name accessible files.\n")
    try:
        initialize(args, tls, compose_file, env_file, overlays)
    except (InitError, preflight.PreflightError, smoke.SmokeError, ComposeSecretError) as error:
        parser.exit(1, f"{error}\n")
    except KeyboardInterrupt:
        parser.exit(130, "Deployment initialization was interrupted.\n")

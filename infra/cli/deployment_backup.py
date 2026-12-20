"""在同一 Compose 项目的维护窗口内生成 v3 数据库和对象备份。"""

import hashlib
import io
import json
import re
import shutil
import subprocess
import tarfile
import tempfile
import uuid
from dataclasses import dataclass, field
from datetime import datetime, timezone
from pathlib import Path, PurePosixPath
from urllib.parse import parse_qsl, unquote, urlsplit

from backup_verification import BackupVerificationError, backup_files, verify_backup
from compose_preflight import COMPOSE_ROOT, warn
from deployment_init import (
    CONTAINER_ID,
    STUDENT_GATEWAY,
    Compose,
    InitError,
    service_environment,
)

DATABASE_SERVICES = {"postgres", "redis", "minio", "qdrant"}
GATEWAY_SERVICES = {"api-gateway", STUDENT_GATEWAY}
PROJECT_LABEL = "com.docker.compose.project"
SERVICE_LABEL = "com.docker.compose.service"
CONTAINER_FORMAT = '{{.ID}}|{{.Label "com.docker.compose.service"}}|{{.Label "com.docker.compose.oneoff"}}'
REFERENCE_QUERY = """
SELECT COALESCE(json_agg(x ORDER BY x.id), '[]'::json)::text
FROM (SELECT id::text, storage_bucket, storage_key, size_bytes, hash_sha256
      FROM public.file_asset WHERE deleted_at IS NULL AND lifecycle_status IN ('active','orphan_recovered')) x
"""
SCHEMA_QUERY = "SELECT count(*) || '|' || COALESCE(max(left(filename, 6)), '') FROM public.schema_migration"
MIRROR_COMMAND = """
scheme=http
if [ "$EDUGRADE_MINIO_USE_SSL" = "true" ]; then scheme=https; fi
mc alias set edugrade "$scheme://minio:9000" "$EDUGRADE_MINIO_ROOT_USER" "$EDUGRADE_MINIO_ROOT_PASSWORD" >/dev/null
mc mirror --overwrite "edugrade/$EDUGRADE_FILE_BUCKET" /backup
"""


class BackupError(ValueError):
    """只保留运维步骤与失败原因，避免输出容器中的凭据。"""


@dataclass(frozen=True)
class Deployment:
    project: str
    environment: str
    database: str
    user: str
    bucket: str
    tls: bool
    postgres: str
    minio: str


@dataclass(frozen=True)
class RecoveryGateway:
    container: str
    configured: dict = field(repr=False)
    deployed: dict | None = field(repr=False)


def project_containers(compose, project, *, gateway_only=False):
    error = "Cannot identify containers in the backup Compose project."
    filters = ["--filter", f"label={PROJECT_LABEL}={project}"]
    if gateway_only:
        # 即使关闭学生 profile，留在项目中的已停止常驻网关也可能持有旧目标。
        filters += ["--all", "--filter", f"label={SERVICE_LABEL}"]
    output = compose.docker("ps", "--no-trunc", *filters, "--format", CONTAINER_FORMAT, capture=True, error=error)
    result = {}
    for line in output.splitlines():
        parts = line.split("|")
        if len(parts) != 3 or not CONTAINER_ID.fullmatch(parts[0]) or not re.fullmatch(r"[\w.-]+", parts[1]):
            raise BackupError(error)
        container, service, oneoff = parts
        if not gateway_only or (service in GATEWAY_SERVICES and oneoff.lower() != "true"):
            result[container] = service
    return result


def inspect_containers(compose, project, containers):
    if not containers:
        return {}
    error = "Cannot confirm the deployed containers belong to the backup Compose project."
    output = compose.docker("inspect", *containers, capture=True, error=error)
    try:
        inspected = {item["Id"]: item for item in json.loads(output)}
        if inspected.keys() != containers.keys():
            raise ValueError
        for container, service in containers.items():
            labels = inspected[container]["Config"]["Labels"]
            if labels.get(PROJECT_LABEL) != project or labels.get(SERVICE_LABEL) != service:
                raise ValueError
        return inspected
    except (AttributeError, KeyError, TypeError, ValueError):
        raise BackupError(error) from None


def inspected_environment(details):
    try:
        return dict(entry.split("=", 1) for entry in details["Config"]["Env"])
    except (AttributeError, KeyError, TypeError, ValueError):
        raise BackupError("Cannot determine a deployed container environment.") from None


def one_running(containers, service):
    matches = [container for container, name in containers.items() if name == service]
    if len(matches) != 1:
        raise BackupError(f"Expected exactly one running {service} container for this Compose project.")
    return matches[0]


def postgres_target_matches(dsn, database):
    try:
        uri = urlsplit(dsn)
        overrides = {key.lower() for key, _ in parse_qsl(uri.query, keep_blank_values=True)}
        return (
            uri.scheme in {"postgres", "postgresql"} and uri.hostname == "postgres" and uri.port in (None, 5432)
            and uri.path.startswith("/") and unquote(uri.path[1:]) == database
            and not overrides.intersection({"host", "hostaddr", "port", "dbname", "database"})
        )
    except (AttributeError, TypeError, ValueError):
        return False


def read_deployed_dsn(compose, container, file_path):
    return read_deployed_file(compose, container, file_path,
                              error="Cannot read the configured PostgreSQL target from the deployed gateway.")


def read_deployed_file(compose, container, file_path, *, error):
    """从容器中读取小型凭据文件，不把内容写入宿主机。"""
    path = PurePosixPath(file_path)
    if not path.is_absolute() or ".." in path.parts:
        raise BackupError(error)
    # docker cp 可读取已停止副本。只从归档流取单个凭据文件，不解包到宿主机。
    try:
        result = subprocess.run(
            ["docker", "cp", "-L", f"{container}:{file_path}", "-"], cwd=compose.directory, env=compose.environment,
            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, check=True,
        )
        with tarfile.open(fileobj=io.BytesIO(result.stdout)) as archive:
            files = archive.getmembers()
            if len(files) != 1 or not files[0].isfile() or not 0 < files[0].size <= 32768:
                raise ValueError
            return archive.extractfile(files[0]).read().decode("utf-8").rstrip("\r\n")
    except (OSError, ValueError, tarfile.TarError, subprocess.SubprocessError):
        raise BackupError(error) from None


def minio_target_matches(api, tls):
    mode = str(api.get("EDUGRADE_MINIO_USE_SSL") or "").strip().lower()
    return (
        str(api.get("EDUGRADE_MINIO_ENDPOINT") or "").lower() == "minio:9000"
        and mode in {"", "0", "1", "t", "f", "true", "false"}
        and (mode in {"1", "t", "true"}) == tls
    )


def validate_gateway_targets(compose, deployment, services, gateways, details, *, operation, check_endpoint=True):
    # 学生域和管理域共用待备份或恢复的数据，但可各自挂载凭据。逐个对照它所用的 Compose 服务。
    by_service = {"api-gateway": []}
    for container, service in gateways.items():
        by_service.setdefault(service, []).append(container)

    checked = []
    for service, containers in by_service.items():
        if service not in services:
            raise BackupError(f"{operation} configuration is missing deployed service {service}.")
        configured = service_environment(services, service)
        endpoint_error = f"{operation} requires the gateway and recovery tools to use the same MinIO endpoint and TLS mode ({service})."
        configured_dsn_error = f"{operation} configuration does not match the configured gateway PostgreSQL target ({service})."
        deployed_dsn_error = f"{operation} configuration does not match the deployed gateway PostgreSQL target ({service})."
        if (configured.get("EDUGRADE_ENV"), configured.get("EDUGRADE_FILE_BUCKET")) != (deployment.environment, deployment.bucket):
            raise BackupError(f"{operation} configuration does not match the configured gateway bucket or environment ({service}).")
        if check_endpoint and not minio_target_matches(configured, deployment.tls):
            raise BackupError(endpoint_error)
        dsn_path = str(configured.get("EDUGRADE_POSTGRES_DSN_FILE") or "").strip()
        dsn = str(configured.get("EDUGRADE_POSTGRES_DSN") or "")
        if dsn_path:
            if not containers or dsn.strip():
                raise BackupError(configured_dsn_error)
        elif not postgres_target_matches(dsn, deployment.database):
            raise BackupError(configured_dsn_error)
        if not containers:
            checked.append(RecoveryGateway("", configured, None))
        for container in containers:
            active = inspected_environment(details[container])
            if (active.get("EDUGRADE_ENV"), active.get("EDUGRADE_FILE_BUCKET")) != (deployment.environment, deployment.bucket):
                raise BackupError(f"{operation} configuration does not match the deployed gateway bucket or environment ({service}).")
            if check_endpoint and not minio_target_matches(active, deployment.tls):
                raise BackupError(endpoint_error)
            active_path = active.get("EDUGRADE_POSTGRES_DSN_FILE", "").strip()
            active_dsn = active.get("EDUGRADE_POSTGRES_DSN", "")
            if active_path != dsn_path or (active_path and active_dsn.strip()):
                raise BackupError(deployed_dsn_error)
            if active_path:
                active_dsn = read_deployed_dsn(compose, container, active_path)
            if not postgres_target_matches(active_dsn, deployment.database):
                raise BackupError(deployed_dsn_error)
            checked.append(RecoveryGateway(container, configured, active))
    return checked


def get_deployment(compose):
    project, services = compose.configuration()
    postgres = service_environment(services, "postgres")
    api = service_environment(services, "api-gateway")
    tools = service_environment(services, "minio-init")
    database, user = postgres.get("POSTGRES_DB"), postgres.get("POSTGRES_USER")
    environment, bucket = api.get("EDUGRADE_ENV"), api.get("EDUGRADE_FILE_BUCKET")
    if not all(isinstance(value, str) and value.strip() for value in (database, user, environment, bucket)) or bucket != tools.get("EDUGRADE_FILE_BUCKET"):
        raise BackupError("Could not determine matching PostgreSQL and MinIO targets from the Compose configuration.")
    if not re.fullmatch(r"[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]", bucket):
        raise BackupError("Invalid source bucket.")
    if not all(tools.get(key) for key in ("EDUGRADE_MINIO_ROOT_USER", "EDUGRADE_MINIO_ROOT_PASSWORD")):
        raise BackupError("Cannot determine MinIO backup credentials from the Compose configuration.")
    tls = tools.get("EDUGRADE_MINIO_USE_SSL") == "true"
    running = project_containers(compose, project)
    postgres_id, minio_id = (one_running(running, service) for service in ("postgres", "minio"))
    gateways = project_containers(compose, project, gateway_only=True)
    details = inspect_containers(compose, project, {postgres_id: "postgres", minio_id: "minio", **gateways})
    active_postgres = inspected_environment(details[postgres_id])
    if (active_postgres.get("POSTGRES_DB"), active_postgres.get("POSTGRES_USER")) != (database, user):
        raise BackupError("Backup configuration does not match the deployed PostgreSQL database or administrator.")
    if (inspected_environment(details[minio_id]).get("EDUGRADE_MINIO_USE_SSL") == "true") != tls:
        raise BackupError("Backup configuration does not match the deployed MinIO TLS mode.")
    deployment = Deployment(project, environment, database, user, bucket, tls, postgres_id, minio_id)
    validate_gateway_targets(compose, deployment, services, gateways, details, operation="Backup")
    tool_image = services["minio-init"].get("image")
    if not isinstance(tool_image, str) or not tool_image:
        raise BackupError("Cannot determine the MinIO backup tool image.")
    # 停写前确认工具镜像可用，维护窗口内不会等待镜像拉取。
    compose.docker("image", "inspect", "--", tool_image, error="MinIO backup tool image is not cached.")
    return deployment


def check_maintenance(compose, deployment):
    current = project_containers(compose, deployment.project)
    if set(current.values()) - DATABASE_SERVICES:
        raise BackupError("Application writers are running during recovery maintenance.")
    if one_running(current, "postgres") != deployment.postgres or one_running(current, "minio") != deployment.minio:
        raise BackupError("A PostgreSQL or MinIO container changed during recovery maintenance.")


def export_postgres(compose, deployment, dump):
    remote = f"/tmp/{dump.name}"
    postgres, user, database = deployment.postgres, deployment.user, deployment.database
    try:
        compose.docker("exec", postgres, "pg_dump", "-U", user, "-d", database, "--format=custom",
                       f"--file={remote}", error="PostgreSQL backup failed.")
        compose.docker("exec", postgres, "pg_restore", "--list", remote, error="PostgreSQL backup verification failed.")
        # Docker 的归档复制无法读取 tmpfs 中的转储。校验后从无 TTY 的 exec 流直接写入二进制文件。
        with dump.open("xb") as stream:
            try:
                subprocess.run(
                    ["docker", "exec", postgres, "cat", remote], cwd=compose.directory, env=compose.environment,
                    stdin=subprocess.DEVNULL, stdout=stream, stderr=subprocess.DEVNULL, check=True,
                )
            except (OSError, ValueError, subprocess.SubprocessError):
                raise BackupError("Copying PostgreSQL backup failed.") from None
    finally:
        try:
            compose.docker("exec", postgres, "rm", "-f", remote, error="Unable to remove the temporary PostgreSQL dump.")
        except InitError as error:
            warn(str(error))
    if not dump.is_file() or dump.stat().st_size == 0:
        raise BackupError("PostgreSQL backup is empty.")


def postgres_query(compose, deployment, query, error):
    return compose.docker(
        "exec", deployment.postgres, "psql", "-X", "-v", "ON_ERROR_STOP=1", "-U", deployment.user,
        "-d", deployment.database, "-Atc", query, error=error, capture=True,
    ).strip()


def file_manifest(directory):
    result = []
    for path in sorted(backup_files(directory)):
        with path.open("rb") as stream:
            sha = hashlib.file_digest(stream, "sha256").hexdigest()
        result.append({"path": path.relative_to(directory).as_posix(), "bytes": path.stat().st_size, "sha256": sha})
    return result


def write_snapshot(compose, deployment, directory, stamp, running, writers):
    dump = directory / f"postgres-{stamp}.dump"
    export_postgres(compose, deployment, dump)
    references = directory / f"file-references-{stamp}.json"
    error = "Reading PostgreSQL file references failed."
    try:
        objects = json.loads(postgres_query(compose, deployment, REFERENCE_QUERY, error))
        if not isinstance(objects, list):
            raise ValueError
    except (ValueError, RecursionError):
        raise BackupError(error) from None
    references.write_text(json.dumps({"scope": "active-and-orphan-recovered", "objects": objects}), encoding="utf-8")
    minio = directory / f"minio-{stamp}"
    minio.mkdir()
    # 固定桶和 TLS 模式。Compose run 无需启动或重建依赖，镜像只写当前的临时目录。
    compose.run("--profile", "tools", "run", "-T", "--rm", "--no-deps", "--pull", "never",
                "-e", f"EDUGRADE_FILE_BUCKET={deployment.bucket}",
                "-e", f"EDUGRADE_MINIO_USE_SSL={str(deployment.tls).lower()}",
                "-v", f"{minio}:/backup", "--entrypoint", "/bin/sh", "minio-init", "-ec", MIRROR_COMMAND,
                error="MinIO backup mirror failed.")
    applied = re.fullmatch(r"([1-9][0-9]*)\|([0-9]{6})", postgres_query(
        compose, deployment, SCHEMA_QUERY, "Reading applied migration evidence failed.",
    ))
    if applied is None:
        raise BackupError("Reading applied migration evidence failed.")
    images = inspect_containers(compose, deployment.project, running)
    try:
        evidence = [{"container": item["Name"].lstrip("/"), "image": item["Config"]["Image"], "id": item["Image"]}
                    for _, item in sorted(images.items())]
    except (AttributeError, KeyError, TypeError):
        raise BackupError("Reading backup image evidence failed.") from None
    manifest = {
        "format_version": 3, "created_at": datetime.now(timezone.utc).isoformat(),
        "source_environment": deployment.environment, "compose_project": deployment.project,
        "applied_migration_count": int(applied[1]), "schema_version": applied[2],
        "postgres_file": dump.name, "minio_directory": minio.name, "references_file": references.name,
        "source_bucket": deployment.bucket, "maintenance_boundary": "compose-writers-stopped",
        "stopped_containers": writers, "images": evidence, "files": file_manifest(directory),
    }
    (directory / f"manifest-{stamp}.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")
    verify_backup(directory, expected_environment=deployment.environment, expected_compose_project=deployment.project)


def create_backup(compose, output):
    deployment = get_deployment(compose)
    output = output.resolve()
    # -v 的 Windows 盘符由 Docker 识别。其它冒号会改变挂载字段，必须在停写前拒绝。
    if ":" in str(output)[len(output.drive):]:
        raise BackupError("Backup output directory contains a colon unsupported by Compose volume paths.")
    output.mkdir(parents=True, exist_ok=True)
    stamp = f"{datetime.now():%Y%m%d-%H%M%S}-{uuid.uuid4().hex}"
    staging = Path(tempfile.mkdtemp(prefix=".edugrade-pending-", dir=output))
    ready = output / f"edugrade-{stamp}"
    writers = []
    try:
        running = project_containers(compose, deployment.project)
        inspect_containers(compose, deployment.project, running)
        # 在停写前记录原运行副本；即使 docker stop 部分失败，finally 仍恢复原来的容器。
        writers = [container for container, name in running.items() if name not in DATABASE_SERVICES]
        if writers:
            compose.docker("stop", "--time", "60", *writers, error="Unable to stop all application writers.")
        check_maintenance(compose, deployment)
        write_snapshot(compose, deployment, staging, stamp, running, writers)
        check_maintenance(compose, deployment)
        # 通过完整 v3 校验后才改为公开目录名，镜像或引用失败不能留下看似成功的备份。
        if staging.resolve() != staging or ready.exists() or ready.is_symlink():
            raise BackupError("Backup output changed before publication.")
        staging.rename(ready)
    finally:
        try:
            if writers:
                compose.docker("start", *writers,
                               error="Unable to restart the original application containers; restore them manually before ending maintenance.")
        finally:
            try:
                if staging.exists() and staging.resolve() == staging:
                    shutil.rmtree(staging)
            except OSError:
                warn(f"Incomplete backup remains in {staging}.")
    return ready


def add_cli_arguments(parser):
    parser.add_argument("--compose-file", type=Path, default=COMPOSE_ROOT / "docker-compose.yml")
    parser.add_argument("--env-file", type=Path, default=COMPOSE_ROOT / ".env")
    parser.add_argument("--output-dir", type=Path, default=COMPOSE_ROOT / "backups")


def run_cli(parser, args):
    try:
        compose_file, env_file = (path.resolve(strict=True) for path in (args.compose_file, args.env_file))
        if not compose_file.is_file() or not env_file.is_file():
            raise OSError
        output = args.output_dir.resolve()
    except (OSError, RuntimeError, ValueError):
        parser.exit(2, "Backup Compose, environment and output paths must be accessible.\n")
    try:
        ready = create_backup(Compose(compose_file, env_file), output)
    except (BackupError, BackupVerificationError, InitError) as error:
        parser.exit(1, f"{error}\n")
    except OSError:
        parser.exit(1, "Backup could not write or publish its output files.\n")
    except KeyboardInterrupt:
        parser.exit(130, "Backup was interrupted.\n")
    print(f"Backup written to {ready}.")

"""共用隔离恢复流程验证备份并锁定目标。演练可清理资源，手动恢复保留创建的库和桶。"""

import base64
import hashlib
import json
import re
import subprocess
import sys
import tempfile
import time
import uuid
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import datetime, timezone
from pathlib import Path

from backup_verification import BackupVerificationError, VerifiedBackup, verify_backup
from compose_preflight import warn
from deployment_backup import (
    REFERENCE_QUERY,
    SCHEMA_QUERY,
    BackupError,
    Deployment,
    RecoveryGateway,
    file_manifest,
    inspect_containers,
    inspected_environment,
    one_running,
    project_containers,
    validate_gateway_targets,
)
from deployment_init import PROJECT_NAME, Compose, InitError, service_environment

MINIO_PRELUDE = """
unset MC_HOST_edugrade MC_CONFIG_ENV_FILE MC_INSECURE MC_CONFIG_DIR
unset HTTP_PROXY http_proxy HTTPS_PROXY https_proxy ALL_PROXY all_proxy
export MC_RESOLVE=minio:9000=127.0.0.1
scheme=http
if [ "$EDUGRADE_MINIO_USE_SSL" = "true" ]; then scheme=https; fi
"""
MINIO_ROOT_ALIAS = '''mc alias set edugrade "$scheme://minio:9000" "$EDUGRADE_MINIO_ROOT_USER" "$EDUGRADE_MINIO_ROOT_PASSWORD" --path on >/dev/null
'''
MINIO_APP_ALIAS = '''mc alias set edugrade "$scheme://minio:9000" "${EDUGRADE_MINIO_APP_ACCESS_KEY:?}" "${EDUGRADE_MINIO_APP_SECRET_KEY:?}" --path on >/dev/null
'''
POSTGRES_SOCKET = ("-h", "/var/run/postgresql", "-p", "5432")
NETWORK_OVERRIDES = ("network_mode", "extra_hosts", "dns", "dns_search", "dns_opt", "links", "external_links")
BUCKET_NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9.-]{1,61}[A-Za-z0-9]")
TARGET_BUCKET_NAME = re.compile(r"[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]")
TARGET_DATABASE_NAME = re.compile(r"[A-Za-z0-9_]{1,63}")
SCHEMA_VERSION = re.compile(r"[0-9]{6}")
REMAP_TEMPLATE = Path(__file__).with_name("restore_bucket_remap.sql")
AUTH_GRANT_CACHE_RESET = Path(__file__).resolve().parents[1] / "docker-compose/scripts/restore-auth-grant-cache.sql"
INVARIANTS = {
    "tenant_exists": "SELECT CASE WHEN count(*) > 0 THEN 1 ELSE 0 END FROM tenant",
    "exam_school_tenant": "SELECT CASE WHEN count(*) = 0 THEN 1 ELSE 0 END FROM exam e JOIN school s ON s.id=e.school_id WHERE e.tenant_id<>s.tenant_id",
    "submission_exam_tenant": "SELECT CASE WHEN count(*) = 0 THEN 1 ELSE 0 END FROM submission s JOIN exam e ON e.id=s.exam_id WHERE s.tenant_id<>e.tenant_id",
    "file_asset_tenant": "SELECT CASE WHEN count(*) = 0 THEN 1 ELSE 0 END FROM file_asset f LEFT JOIN tenant t ON t.id=f.tenant_id WHERE t.id IS NULL",
}


class RestoreError(ValueError):
    """隔离恢复失败。消息只报告校验或动作，不包含 Docker 原始输出。"""


def require_running_service(details: dict, service: str) -> None:
    running = details.get("State", {}).get("Running")
    oneoff = details.get("Config", {}).get("Labels", {}).get("com.docker.compose.oneoff", "")
    if running is not True or str(oneoff).lower() == "true":
        raise RestoreError(f"Expected a running {service} service container for the isolated restore.")


def restore_config(compose: Compose, *overrides: str, profile: str = "tools") -> dict:
    failure = "Cannot resolve the Compose configuration for the isolated restore."
    try:
        config = json.loads(compose.run(*overrides, "--profile", profile, "config", "--format", "json",
                                        error=failure, capture=True))
        if not isinstance(config["services"], dict) or not isinstance(config["networks"], dict):
            raise TypeError
        return config
    except (KeyError, TypeError, ValueError):
        raise RestoreError(failure) from None


def require_project_network(compose: Compose, project: str, config: dict, container: str, details: dict) -> None:
    failure = "The MinIO restore tool must use a project-owned private network without DNS overrides."
    try:
        minio = config["services"]["minio"]
        tool = config["services"]["minio-init"]
        if any(tool.get(key) for key in NETWORK_OVERRIDES) or len(tool["networks"]) != 1:
            raise ValueError
        network = next(iter(tool["networks"]))
        if network not in minio["networks"]:
            raise ValueError
        declared = config["networks"][network]
        if declared.get("external") or declared.get("driver", "bridge") != "bridge":
            raise ValueError
        name = declared["name"]
        attached = details["NetworkSettings"]["Networks"][name]
        network_id = attached["NetworkID"]
        if not re.fullmatch(r"[a-f0-9]{64}", network_id):
            raise ValueError
        (live_network,) = json.loads(compose.docker("network", "inspect", network_id, error=failure, capture=True))
        labels = live_network["Labels"]
        if (live_network["Id"] != network_id or live_network["Name"] != name
                or live_network["Driver"] != "bridge" or live_network["Scope"] != "local"
                or labels.get("com.docker.compose.project") != project
                or labels.get("com.docker.compose.network") != network
                or container not in live_network["Containers"]):
            raise ValueError
    except (AttributeError, KeyError, StopIteration, TypeError, ValueError):
        raise RestoreError(failure) from None


@dataclass(frozen=True)
class RestoreDeployment:
    targets: Deployment
    tools: dict = field(repr=False)
    gateways: list[RecoveryGateway] = field(repr=False)
    deployed_minio: dict = field(repr=False)


def restore_deployment(compose: Compose, expected_project: str, *, operation: str,
                       primary_allowed: bool = False, production_allowed: bool = False) -> RestoreDeployment:
    # profile 关闭后仍应校验学生域的现有副本。只展开配置，不启用或启动服务。
    config = restore_config(compose, profile="*")
    project, services = config.get("name"), config["services"]
    if project != expected_project:
        raise RestoreError("Deployed PostgreSQL Compose project does not match ExpectedComposeProject.")
    compose.prefix.extend(("--project-name", project))

    postgres = service_environment(services, "postgres")
    gateway = service_environment(services, "api-gateway")
    tools = service_environment(services, "minio-init")
    database, user = postgres.get("POSTGRES_DB"), postgres.get("POSTGRES_USER")
    environment, bucket = gateway.get("EDUGRADE_ENV"), gateway.get("EDUGRADE_FILE_BUCKET")
    if not all(isinstance(value, str) and value.strip() for value in (database, user, environment, bucket)):
        raise RestoreError("Cannot determine the Compose database, environment and bucket.")
    if bucket != tools.get("EDUGRADE_FILE_BUCKET"):
        raise RestoreError("Gateway and recovery tools do not agree on the configured bucket.")
    if not all(isinstance(tools.get(key), str) and tools[key].strip()
               for key in ("EDUGRADE_MINIO_ROOT_USER", "EDUGRADE_MINIO_ROOT_PASSWORD")):
        raise RestoreError("Cannot determine MinIO restore credentials from the Compose configuration.")
    if tools.get("EDUGRADE_MINIO_USE_SSL") not in (None, "", "true", "false"):
        raise RestoreError("MinIO restore TLS mode is invalid.")
    tls = tools.get("EDUGRADE_MINIO_USE_SSL") == "true"
    environment_name = environment.strip().lower()
    if primary_allowed and environment_name not in {"development", "dev", "test", "local"} and not production_allowed:
        raise RestoreError("Refusing to restore into a production-like environment without --allow-production-restore.")
    if not primary_allowed and environment_name in {"production", "prod"}:
        raise RestoreError(f"{operation} refuses a production environment.")
    check_endpoint = operation != "Restore drill"
    tool = services.get("minio-init", {})
    tool_image = tool.get("image") if isinstance(tool, dict) else None
    if not isinstance(tool_image, str) or not tool_image.strip():
        raise RestoreError("Cannot determine the MinIO restore tool image.")

    running = project_containers(compose, project)
    postgres_id, minio_id = (one_running(running, name) for name in ("postgres", "minio"))
    gateways = project_containers(compose, project, gateway_only=True)
    details = inspect_containers(compose, project, {postgres_id: "postgres", minio_id: "minio", **gateways})
    require_running_service(details[postgres_id], "postgres")
    require_running_service(details[minio_id], "minio")
    active_postgres = inspected_environment(details[postgres_id])
    if (active_postgres.get("POSTGRES_DB"), active_postgres.get("POSTGRES_USER")) != (database, user):
        raise RestoreError("Restore configuration does not match the deployed PostgreSQL database or administrator.")
    # pg_restore 等工具使用本容器的 Unix 套接字，拒绝可绕开指定主机的 libpq 环境配置。
    if any(active_postgres.get(key) for key in ("PGHOSTADDR", "PGSERVICE")):
        raise RestoreError("Restore configuration cannot override the deployed PostgreSQL connection target.")
    deployed_minio = inspected_environment(details[minio_id])
    if (deployed_minio.get("EDUGRADE_MINIO_USE_SSL") == "true") != tls:
        raise RestoreError("Restore configuration does not match the deployed MinIO TLS mode.")
    require_project_network(compose, project, config, minio_id, details[minio_id])

    targets = Deployment(project, environment, database, user, bucket, tls, postgres_id, minio_id)
    try:
        # 手动恢复也会改目标库和桶。核对网关与工具使用同一个 MinIO 服务。
        checked_gateways = validate_gateway_targets(compose, targets, services, gateways, details,
                                                   operation=operation, check_endpoint=check_endpoint)
    except BackupError as error:
        raise RestoreError(str(error)) from None

    compose.docker("image", "inspect", "--", tool_image, error="MinIO restore tool image is not cached.")
    return RestoreDeployment(targets, tools, checked_gateways, deployed_minio)


def isolated_deployment(compose: Compose, expected_project: str, *, manual: bool = False) -> Deployment:
    operation = "Manual restore" if manual else "Restore drill"
    return restore_deployment(compose, expected_project, operation=operation).targets


def validate_dump(compose: Compose, postgres: str, dump: Path) -> None:
    error = "PostgreSQL dump validation failed."
    # --list 只读归档目录，子进程可能提前关闭输入，完整摘要在正式恢复流上核对。
    try:
        with dump.open("rb") as stream:
            subprocess.run(["docker", "exec", "-i", postgres, "pg_restore", "--list"], cwd=compose.directory,
                           env=compose.environment, stdin=stream, stdout=subprocess.DEVNULL,
                           stderr=subprocess.DEVNULL, check=True)
    except (OSError, ValueError, subprocess.SubprocessError):
        raise RestoreError(error) from None


def restore_bind(path: Path, location: str) -> str:
    if ":" in str(path)[len(path.drive):]:
        raise RestoreError("Restore directory contains a colon unsupported by Compose volume paths.")
    return f"{path}:{location}"


@dataclass
class RestoreResources:
    compose: Compose
    deployment: Deployment
    database: str
    bucket: str
    database_created: bool = field(default=False, init=False)
    bucket_created: bool = field(default=False, init=False)
    minio_override: Path | None = field(default=None, init=False)

    def prepare_minio_runner(self, override: Path) -> None:
        # 保留 Compose 的工具凭据与 CA 挂载，网络直接加入已确认容器的命名空间。
        # mc 固定拨号至该命名空间的回环地址，同时仍用 minio 校验 TLS 主机名。
        mode = f"container:{self.deployment.minio}"
        override.write_text(f"services:\n  minio-init:\n    networks: !reset null\n    network_mode: {mode}\n",
                            encoding="utf-8")
        config = restore_config(self.compose, "-f", str(override))
        tool = config["services"].get("minio-init", {})
        if config.get("name") != self.deployment.project or tool.get("network_mode") != mode or tool.get("networks"):
            raise RestoreError("Cannot pin the MinIO recovery tool to the verified container network namespace.")
        self.minio_override = override

    def _assert_original_service(self, service: str, container: str) -> None:
        running = project_containers(self.compose, self.deployment.project)
        if one_running(running, service) != container:
            raise RestoreError(f"The original {service} container changed during the isolated restore.")
        details = inspect_containers(self.compose, self.deployment.project, {container: service})
        require_running_service(details[container], service)

    def create_database(self) -> None:
        if self.minio_override is None:
            raise RestoreError("MinIO restore destination must be pinned before database creation.")
        self._assert_original_service("postgres", self.deployment.postgres)
        if self.database_created or self.database == self.deployment.database:
            raise RestoreError("Restore requires a new isolated database.")
        self.compose.docker("exec", self.deployment.postgres, "createdb", "-U", self.deployment.user,
                            *POSTGRES_SOCKET, "--maintenance-db=postgres", "-T", "template0", "--", self.database,
                            error="Unable to create the isolated PostgreSQL database. Use an unused target name.")
        # 创建调用失败时目标可能已经由别人持有；只有明确成功才登记。
        self.database_created = True

    def _minio(self, action: str, error: str, *, volume: str = "", app_credentials: dict | None = None) -> None:
        if self.minio_override is None:
            raise RestoreError("MinIO restore destination is not pinned.")
        self._assert_original_service("minio", self.deployment.minio)
        mounts = ("-v", volume) if volume else ()
        alias = MINIO_ROOT_ALIAS
        forwarded = ()
        environment = None
        if app_credentials is not None:
            alias = MINIO_APP_ALIAS
            # 转发已和网关核对的凭据。Compose 文件重新解析时，其他凭据不能替代本次用于验证的应用身份。
            forwarded = tuple(value for key in app_credentials for value in ("-e", key))
            environment = self.compose.environment | app_credentials
        self.compose.run("-f", str(self.minio_override), "--profile", "tools", "run", "-T", "--rm", "--no-deps", "--pull", "never",
                         "-e", f"EDUGRADE_MINIO_USE_SSL={str(self.deployment.tls).lower()}",
                         *forwarded, *mounts, "--entrypoint", "/bin/sh", "minio-init", "-ec", MINIO_PRELUDE + alias + action,
                         "--", self.bucket, error=error, environment=environment)

    def create_bucket(self) -> None:
        # 调用方要在数据库恢复后验证账本和引用，再到这里创建桶。
        if not self.database_created or self.bucket_created or self.bucket == self.deployment.bucket:
            raise RestoreError("Restore requires a new isolated bucket after the database is created.")
        self._minio('mc mb "edugrade/$1"', "Unable to create the isolated MinIO bucket. Use an unused target name.")
        self.bucket_created = True

    def _require_database(self) -> None:
        if not self.database_created:
            raise RestoreError("Restore does not own the target database.")

    def _require_bucket(self) -> None:
        if not self.bucket_created:
            raise RestoreError("Restore does not own the target bucket.")

    def postgres_query(self, query: str, *, error: str) -> str:
        self._require_database()
        return self.compose.docker(
            "exec", self.deployment.postgres, "psql", "-X", "-v", "ON_ERROR_STOP=1", "-U", self.deployment.user,
            *POSTGRES_SOCKET, "-d", self.database, "-Atc", query, error=error, capture=True,
        ).strip()

    def restore_dump(self, dump: Path, expected: tuple[int, str]) -> None:
        self._require_database()
        self._stream_dump(dump, expected)

    def _stream_dump(self, dump: Path, expected: tuple[int, str], *, clean: bool = False,
                     before_start: Callable[[], None] | None = None) -> None:
        arguments = ["docker", "exec", "-i", self.deployment.postgres, "pg_restore", "-U", self.deployment.user,
                     *POSTGRES_SOCKET, "-d", self.database, "--exit-on-error", "--single-transaction"]
        if clean:
            arguments.extend(("--clean", "--if-exists"))
        checksum = hashlib.sha256()
        size = 0
        # 对真正写入 Docker stdin 的字节计数和校验。归档被换掉时不能进入对象写入或生成验收证据。
        try:
            with dump.open("rb") as stream:
                if before_start is not None:
                    before_start()
                with subprocess.Popen(arguments, cwd=self.compose.directory, env=self.compose.environment,
                                      stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as restore:
                    with restore.stdin:
                        for block in iter(lambda: stream.read(1024 * 1024), b""):
                            if restore.stdin.write(block) != len(block):
                                raise OSError
                            size += len(block)
                            checksum.update(block)
                    if restore.wait():
                        raise OSError
        except (BackupError, InitError, RestoreError):
            raise
        except (OSError, ValueError, subprocess.SubprocessError):
            operation = "primary" if clean else "isolated"
            raise RestoreError(f"PostgreSQL {operation} restore failed.") from None
        if (size, checksum.hexdigest()) != expected:
            raise RestoreError("The PostgreSQL dump bytes sent to restore do not match the verified backup.")

    def restore_objects(self, backup_path: Path, readback_path: Path) -> None:
        self._require_bucket()
        self._mirror_objects(backup_path, error="MinIO isolated restore failed.")
        self._readback_objects(readback_path, error="Reading isolated MinIO objects failed.")

    def _mirror_objects(self, backup_path: Path, *, error: str) -> None:
        # 源目录只读挂载。目标读回来自 MinIO，复制命令成功不足以证明目标对象正确。
        self._minio('mc mirror --overwrite /restore-source "edugrade/$1"', error,
                    volume=restore_bind(backup_path, "/restore-source:ro"))

    def _readback_objects(self, readback_path: Path, *, error: str, app_credentials: dict | None = None) -> None:
        readback = 'mc ls "edugrade/$1" >/dev/null && mc mirror "edugrade/$1" /restore-readback'
        if sys.platform == "linux":
            # 以容器看到的挂载所有权为准。否则 Linux 宿主临时目录可能留有不能删除的 root 文件。
            readback = f"""owner=$(stat -c '%u:%g' /restore-readback)
status=0
{readback} || status=$?
chown -R "$owner" /restore-readback
exit "$status"
"""
        self._minio(readback, error, volume=restore_bind(readback_path, "/restore-readback"),
                    app_credentials=app_credentials)

    def remap_bucket(self, source: str, references: list[dict]) -> None:
        self._require_database()
        self._require_bucket()
        if source == self.bucket:
            return
        if not BUCKET_NAME.fullmatch(source) or not BUCKET_NAME.fullmatch(self.bucket):
            raise RestoreError("Invalid bucket for database remapping.")
        encoded = base64.b64encode(json.dumps(references, ensure_ascii=False).encode("utf-8")).decode("ascii")
        # 批量引用走 stdin，避免超过宿主机命令行长度。模板只插入受校验的桶名及 base64。
        sql = (REMAP_TEMPLATE.read_text(encoding="utf-8").replace("@SOURCE_BUCKET@", source)
               .replace("@TARGET_BUCKET@", self.bucket).replace("@VERIFIED_REFERENCES@", encoded))
        try:
            subprocess.run(
                ["docker", "exec", "-i", self.deployment.postgres, "psql", "-X", "-v", "ON_ERROR_STOP=1",
                 "-U", self.deployment.user, *POSTGRES_SOCKET, "-d", self.database, "-f", "-"],
                cwd=self.compose.directory, env=self.compose.environment, input=sql.encode("utf-8"),
                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=True,
            )
        except (OSError, ValueError, subprocess.SubprocessError):
            raise RestoreError("Restored database bucket remapping failed.") from None

    def cleanup(self) -> tuple[str, ...]:
        """尝试清理已登记的资源。调用方在报告清理失败时保留原始恢复错误。"""
        errors = []
        if self.database_created:
            try:
                self._assert_original_service("postgres", self.deployment.postgres)
                self.compose.docker("exec", self.deployment.postgres, "dropdb", "-U", self.deployment.user,
                                    *POSTGRES_SOCKET, "--maintenance-db=postgres", "--if-exists", "--", self.database,
                                    error="Unable to remove the isolated PostgreSQL database.")
                self.database_created = False
            except (BackupError, InitError, RestoreError) as error:
                errors.append(f"Database '{self.database}' remains: {error}")
        if self.bucket_created:
            try:
                self._minio('mc rb --force "edugrade/$1"', "Unable to remove the isolated MinIO bucket.")
                self.bucket_created = False
            except (BackupError, InitError, RestoreError) as error:
                errors.append(f"Bucket '{self.bucket}' remains: {error}")
        return tuple(errors)


def prepare_restore_drill(
    compose: Compose, backup_directory: Path, expected_project: str,
) -> tuple[VerifiedBackup, RestoreResources]:
    """校验备份和目标项目。成功只表示可以开始隔离恢复，尚未创建数据库或桶。"""
    backup = verify_restore_input(backup_directory, expected_project)
    deployment = isolated_deployment(compose, expected_project)
    suffix = uuid.uuid4().hex
    database, bucket = f"edugrade_restore_drill_{suffix}", f"edugrade-restore-drill-{suffix}"
    return backup, prepare_restore_targets(compose, backup, deployment, database, bucket)


def verify_restore_input(backup_directory: Path, expected_project: str) -> VerifiedBackup:
    if not PROJECT_NAME.fullmatch(expected_project):
        raise RestoreError("ExpectedComposeProject must name a Compose project.")
    # 来源项目属于备份证据，和隔离目标项目可以不同。包损坏时不调用 Docker。
    backup = verify_backup(backup_directory)
    restore_bind(backup.minio_path, "/restore-source:ro")
    schema_version = backup.manifest.get("schema_version")
    if schema_version is not None and (not isinstance(schema_version, str) or not SCHEMA_VERSION.fullmatch(schema_version)):
        raise RestoreError("Backup schema version is invalid.")
    return backup


def prepare_restore_targets(compose: Compose, backup: VerifiedBackup, deployment: Deployment, database: str,
                            bucket: str) -> RestoreResources:
    if database == deployment.database or bucket == deployment.bucket:
        raise RestoreError("Restore requires an isolated database and bucket.")
    validate_dump(compose, deployment.postgres, backup.postgres_path)
    return RestoreResources(compose, deployment, database, bucket)


def database_references(resources: RestoreResources) -> list[dict]:
    error = "Reading restored database file references failed."
    try:
        values = json.loads(resources.postgres_query(REFERENCE_QUERY, error=error))
        if not isinstance(values, list) or any(not isinstance(item, dict) for item in values):
            raise ValueError
    except (ValueError, RecursionError):
        raise RestoreError(error) from None
    return values


def require_references(expected: list[dict], actual: list[dict], bucket: str) -> None:
    error = "Restored database file references differ from the backup."
    try:
        by_id = {item["id"]: item for item in actual}
        if len(expected) != len(actual) or len(by_id) != len(actual):
            raise ValueError
        for reference in expected:
            found = by_id[reference["id"]]
            if (found["storage_bucket"] != bucket or found["storage_key"] != reference["storage_key"]
                    or type(found["size_bytes"]) is not int or found["size_bytes"] != reference["size_bytes"]
                    or found["hash_sha256"].lower() != reference["hash_sha256"].lower()):
                raise ValueError
    except (AttributeError, KeyError, TypeError, ValueError):
        raise RestoreError(error) from None


def verify_restored_schema(resources: RestoreResources, manifest: dict) -> None:
    error = "Restored database schema history validation failed."
    actual = resources.postgres_query(SCHEMA_QUERY, error=error)
    applied = re.fullmatch(r"([1-9][0-9]{0,9})\|([0-9]{6})", actual)
    if (applied is None or int(applied[1]) != int(manifest["applied_migration_count"])
            or (manifest.get("schema_version") and applied[2] != manifest["schema_version"])):
        raise RestoreError(error)


def reset_restored_auth_grant_cache(resources: RestoreResources) -> None:
    # 新库以后也可接到原 Redis。恢复操作先换世代，避免复用另一条事务历史的授权投影。
    error = "Restored authorization cache journal reset failed."
    query = AUTH_GRANT_CACHE_RESET.read_text(encoding="utf-8")
    if resources.postgres_query(query, error=error) != "DO":
        raise RestoreError(error)


def expected_objects(backup: VerifiedBackup) -> dict:
    return {path.relative_to(backup.minio_path).as_posix(): evidence
            for path, evidence in backup.file_evidence.items() if path.is_relative_to(backup.minio_path)}


def restore_new_targets(backup: VerifiedBackup, resources: RestoreResources, *, drill: bool, keep: bool) -> tuple[float, int]:
    source_bucket = backup.manifest["source_bucket"]
    source_objects = expected_objects(backup)
    verified_at = None
    with tempfile.TemporaryDirectory(prefix="edugrade-restore-readback-") as temp:
        scratch = Path(temp).resolve()
        readback = scratch / "objects"
        readback.mkdir()
        restore_bind(readback, "/restore-readback")
        resources.prepare_minio_runner(scratch / "minio-network.override.yml")
        try:
            resources.create_database()
            resources.restore_dump(backup.postgres_path, backup.file_evidence[backup.postgres_path])
            references = database_references(resources)
            require_references(backup.references, references, source_bucket)
            verify_restored_schema(resources, backup.manifest)
            reset_restored_auth_grant_cache(resources)
            resources.create_bucket()
            resources.restore_objects(backup.minio_path, readback)
            downloaded = {item["path"]: (item["bytes"], item["sha256"]) for item in file_manifest(readback)}
            if source_objects != downloaded:
                raise RestoreError("Restored MinIO object size, path or hash does not match the backup.")
            resources.remap_bucket(source_bucket, references)
            require_references(backup.references, database_references(resources), resources.bucket)
            if drill:
                for name, query in INVARIANTS.items():
                    error = f"Restore drill database invariant failed: {name}."
                    if resources.postgres_query(query, error=error) != "1":
                        raise RestoreError(error)
            verified_at = time.monotonic()
            return verified_at, len(source_objects)
        finally:
            if keep:
                if verified_at is None:
                    warn_retained_targets(resources, drill=drill)
            else:
                failures = resources.cleanup()
                if failures:
                    message = "Restore drill cleanup failed: " + " ".join(failures)
                    # 有恢复错误时先保留原错误。清理未完成时也不能发出成功证据。
                    if verified_at is not None:
                        raise RestoreError(message)
                    warn(message)


def warn_retained_targets(resources: RestoreResources, *, drill: bool) -> None:
    # 创建失败的名字可能属于其他操作者。只报告本次已确认创建的资源。
    retained = []
    if resources.database_created:
        retained.append(f"Database: {resources.database}.")
    if resources.bucket_created:
        retained.append(f"Bucket: {resources.bucket}.")
    if retained:
        operation = "Drill" if drill else "Manual restore"
        warn(f"{operation} retained created resources for inspection. {' '.join(retained)}")


def restore_evidence(backup: VerifiedBackup, resources: RestoreResources, *, started: datetime, seconds: float,
                     object_count: int, keep: bool) -> dict:
    return {
        "succeeded": True,
        "mode": "logical-snapshot",
        "started_at": started.isoformat(),
        "completed_at": datetime.now(timezone.utc).isoformat(),
        "recovery_seconds": round(seconds, 3),
        "backup_created_at": backup.manifest["created_at"],
        "source_environment": backup.manifest.get("source_environment"),
        "source_compose_project": backup.manifest.get("compose_project"),
        "target_compose_project": resources.deployment.project,
        "schema_version": backup.manifest.get("schema_version"),
        "applied_migration_count": int(backup.manifest["applied_migration_count"]),
        "database": resources.database,
        "bucket": resources.bucket,
        "cleanup": "retained" if keep else "removed",
        "object_count": object_count,
        "verified_file_references": len(backup.references),
        "reference_bytes_and_hashes_verified": True,
    }


def restore_drill(compose: Compose, backup_directory: Path, project: str, *, keep: bool = False) -> dict:
    started = datetime.now(timezone.utc)
    timer = time.monotonic()
    backup, resources = prepare_restore_drill(compose, backup_directory, project)
    verified_at, object_count = restore_new_targets(backup, resources, drill=True, keep=keep)
    return restore_evidence(backup, resources, started=started, seconds=verified_at - timer,
                            object_count=object_count, keep=keep)


def validate_restore_names(database: str, bucket: str, *, confirmed: bool, operation: str) -> None:
    if not confirmed:
        raise RestoreError(f"{operation} requires --confirm-restore.")
    if not TARGET_DATABASE_NAME.fullmatch(database):
        raise RestoreError("TargetDatabase must be a PostgreSQL identifier of 1 to 63 ASCII characters.")
    if not TARGET_BUCKET_NAME.fullmatch(bucket):
        raise RestoreError("TargetBucket is not a valid S3 bucket name.")


def restore_manual(compose: Compose, backup_directory: Path, project: str, *, database: str, bucket: str,
                   confirmed: bool = False) -> dict:
    """从 v3 备份恢复到明确指定的新库和新桶。异常后保留已创建的目标供维护者检查。"""
    validate_restore_names(database, bucket, confirmed=confirmed, operation="Manual restore")
    started = datetime.now(timezone.utc)
    timer = time.monotonic()
    backup = verify_restore_input(backup_directory, project)
    deployment = isolated_deployment(compose, project, manual=True)
    resources = prepare_restore_targets(compose, backup, deployment, database, bucket)
    # 调用方自行决定何时处理手动恢复的目标，即使中途失败也不自动删除。
    verified_at, object_count = restore_new_targets(backup, resources, drill=False, keep=True)
    return restore_evidence(backup, resources, started=started, seconds=verified_at - timer,
                            object_count=object_count, keep=True)


def add_target_cli_arguments(parser) -> None:
    parser.add_argument("--backup-directory", type=Path, required=True)
    parser.add_argument("--compose-file", type=Path, required=True)
    parser.add_argument("--env-file", type=Path, required=True)
    parser.add_argument("--expected-compose-project", required=True)


def add_cli_arguments(parser) -> None:
    add_target_cli_arguments(parser)
    parser.add_argument("--keep-drill-data", action="store_true")


def add_manual_cli_arguments(parser) -> None:
    add_target_cli_arguments(parser)
    parser.add_argument("--target-database", required=True)
    parser.add_argument("--target-bucket", required=True)
    parser.add_argument("--confirm-restore", action="store_true", required=True)


def run_cli(parser, args, *, manual: bool = False) -> None:
    operation = "Manual restore" if manual else "Restore drill"
    try:
        compose_file, env_file = (path.resolve(strict=True) for path in (args.compose_file, args.env_file))
        if not compose_file.is_file() or not env_file.is_file():
            raise OSError
    except (OSError, RuntimeError, ValueError):
        parser.exit(2, f"{operation} Compose and environment files must be accessible.\n")
    try:
        compose = Compose(compose_file, env_file)
        if manual:
            evidence = restore_manual(compose, args.backup_directory, args.expected_compose_project,
                                      database=args.target_database, bucket=args.target_bucket,
                                      confirmed=args.confirm_restore)
        else:
            evidence = restore_drill(compose, args.backup_directory, args.expected_compose_project,
                                     keep=args.keep_drill_data)
    except (BackupError, BackupVerificationError, InitError, RestoreError) as error:
        parser.exit(1, f"{error}\n")
    except OSError:
        parser.exit(1, f"{operation} could not read its backup or write its verification files.\n")
    except KeyboardInterrupt:
        parser.exit(130, f"{operation} was interrupted.\n")
    print(json.dumps(evidence, indent=2))

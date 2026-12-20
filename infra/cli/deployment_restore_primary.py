"""主恢复维护窗口内恢复部署的主库和主桶，并以网关身份验证对象。"""

import json
import tempfile
import time
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from dataclasses import dataclass, field
from datetime import datetime, timezone
from pathlib import Path

from backup_verification import BackupVerificationError
from compose_preflight import warn
from deployment_backup import (
    DATABASE_SERVICES,
    BackupError,
    check_maintenance,
    file_manifest,
    inspect_containers,
    project_containers,
    read_deployed_file,
)
from deployment_init import Compose, InitError
from deployment_restore import (
    POSTGRES_SOCKET,
    RestoreDeployment,
    RestoreError,
    RestoreResources,
    add_manual_cli_arguments,
    database_references,
    expected_objects,
    require_references,
    reset_restored_auth_grant_cache,
    restore_bind,
    restore_deployment,
    restore_evidence,
    validate_dump,
    validate_restore_names,
    verify_restore_input,
    verify_restored_schema,
)

APPLICATION_KEYS = ("EDUGRADE_MINIO_APP_ACCESS_KEY", "EDUGRADE_MINIO_APP_SECRET_KEY")
ROOT_FILE_PROBE = """if [ -e "$1" ] || [ -L "$1" ]; then
    test -f "$1" && test -r "$1" || exit 1
    printf 'present\\n'
    head -c 32769 -- "$1"
else
    printf 'missing\\n'
fi
"""


def primary_application_credentials(compose: Compose, deployment: RestoreDeployment) -> dict[str, str]:
    """以常驻网关的实际容器设置为准，文件凭据也可由已停止的副本读取。"""
    error = "Primary restore requires matching MinIO application credentials in the gateway and recovery tools."
    credentials = {key: deployment.tools.get(key) for key in APPLICATION_KEYS}
    if any(not isinstance(value, str) or not value.strip() for value in credentials.values()):
        raise RestoreError(error)
    access_key = credentials[APPLICATION_KEYS[0]]
    if access_key == deployment.tools.get("EDUGRADE_MINIO_ROOT_USER"):
        raise RestoreError(error)
    for gateway in deployment.gateways:
        active = gateway.configured if gateway.deployed is None else gateway.deployed
        for key, expected in credentials.items():
            configured_path = str(gateway.configured.get(key + "_FILE") or "").strip()
            actual_path = str(active.get(key + "_FILE") or "").strip()
            configured_value = str(gateway.configured.get(key) or "")
            actual_value = str(active.get(key) or "")
            if actual_path != configured_path:
                raise RestoreError(error)
            if configured_path:
                if not gateway.container or configured_value.strip() or actual_value.strip():
                    raise RestoreError(error)
                actual_value = read_deployed_file(compose, gateway.container, actual_path, error=error)
            elif configured_value != expected:
                raise RestoreError(error)
            if actual_value != expected:
                raise RestoreError(error)

    error = "Primary restore cannot verify MinIO using a root or unknown deployed application identity."
    root_user = deployment.deployed_minio.get("MINIO_ROOT_USER")
    if not root_user or access_key == root_user:
        raise RestoreError(error)
    root_path = deployment.deployed_minio.get("MINIO_ROOT_USER_FILE")
    if root_path:
        # MinIO 镜像可声明一个默认文件名。只有文件确实缺失时，才允许只核对环境账号。
        result = compose.docker("exec", deployment.targets.minio, "/bin/sh", "-ec", ROOT_FILE_PROBE,
                                "--", root_path, error=error, capture=True)
        status, _, value = result.partition("\n")
        value = value.rstrip("\r\n")
        if status != "missing" and (status != "present" or not value or len(value) > 32768 or value == access_key):
            raise RestoreError(error)
    return credentials


@dataclass
class PrimaryResources(RestoreResources):
    app_credentials: dict[str, str] = field(repr=False)

    def check_maintenance(self) -> None:
        check_maintenance(self.compose, self.deployment)

    def _require_database(self) -> None:
        self.check_maintenance()

    def _require_bucket(self) -> None:
        self.check_maintenance()

    def restore_primary_dump(self, dump: Path, expected: tuple[int, str], *, recreate: bool,
                             before_start: Callable[[], None]) -> None:
        postgres = self.deployment.postgres
        maintenance_database = "template1" if self.database == "postgres" else "postgres"
        arguments = ("-U", self.deployment.user, *POSTGRES_SOCKET, f"--maintenance-db={maintenance_database}")
        if recreate:
            before_start()
            self.compose.docker("exec", postgres, "dropdb", *arguments, "--if-exists", "--", self.database,
                                error="Unable to remove the primary PostgreSQL database.")
            self.check_maintenance()
            self.compose.docker("exec", postgres, "createdb", *arguments, "--", self.database,
                                error="Unable to recreate the primary PostgreSQL database.")
        self._stream_dump(dump, expected, clean=True, before_start=before_start)

    def restore_objects(self, backup_path: Path, readback_path: Path) -> None:
        self.check_maintenance()
        self._minio('mc mb --ignore-existing "edugrade/$1"', "Unable to create the primary MinIO bucket.")
        self.check_maintenance()
        # 保留主桶中已有且未列入备份的对象。只有备份覆盖的路径才写入。
        self._mirror_objects(backup_path, error="MinIO primary restore failed.")
        self.check_maintenance()
        self._readback_objects(readback_path, app_credentials=self.app_credentials,
                               error="The MinIO application identity could not verify the restored bucket.")


@dataclass
class PrimaryMaintenance:
    resources: PrimaryResources
    original_writers: list[str] = field(default_factory=list, init=False)
    mutation_started: bool = field(default=False, init=False)
    verified: bool = field(default=False, init=False)

    def mark_mutation(self) -> None:
        self.resources.check_maintenance()
        self.mutation_started = True

    @contextmanager
    def hold(self) -> Iterator[None]:
        compose, deployment = self.resources.compose, self.resources.deployment
        failed = False
        try:
            running = project_containers(compose, deployment.project)
            inspect_containers(compose, deployment.project, running)
            # 停写前记录原副本。stop 部分失败时，也可以恢复最初运行的容器。
            self.original_writers = [container for container, service in running.items() if service not in DATABASE_SERVICES]
            if self.original_writers:
                compose.docker("stop", "--time", "60", *self.original_writers, error="Unable to stop all application writers.")
            self.resources.check_maintenance()
            yield
        except BaseException:
            failed = True
            raise
        finally:
            if self.original_writers:
                self._finish(failed)

    def _finish(self, failed: bool) -> None:
        start_command = "docker start " + " ".join(self.original_writers)
        # 变更命令发出后即视为可能写入。只有恢复和核验都成功才允许恢复写入方。
        if self.mutation_started and not self.verified:
            warn(f"Primary restore did not complete verification. Original writers were not restarted. "
                 f"After completing recovery, restart the original containers with: {start_command}")
            return
        try:
            self.resources.compose.docker("start", *self.original_writers,
                                          error=f"Unable to restart the original application containers. Retry: {start_command}")
        except InitError as error:
            # 保留导致恢复中止的错误。重启失败单独报告，避免覆盖停写或校验诊断。
            if not failed:
                raise
            warn(str(error))


@contextmanager
def primary_scratch() -> Iterator[tempfile.TemporaryDirectory]:
    scratch = tempfile.TemporaryDirectory(prefix="edugrade-primary-readback-")
    try:
        yield scratch
    except BaseException:
        try:
            scratch.cleanup()
        except OSError:
            warn("Unable to remove temporary primary restore verification files.")
        raise
    else:
        scratch.cleanup()


def restore_primary(compose: Compose, backup_directory: Path, project: str, *, database: str, bucket: str,
                    confirmed: bool = False, allow_primary_database: bool = False, allow_primary_bucket: bool = False,
                    allow_production_restore: bool = False, recreate_database: bool = False) -> dict:
    """恢复同一部署的主库和主桶。开始写入后，失败时由维护者完成核验和恢复服务。"""
    validate_restore_names(database, bucket, confirmed=confirmed, operation="Primary restore")
    if not (allow_primary_database and allow_primary_bucket):
        raise RestoreError("Primary restore requires both --allow-primary-database and --allow-primary-bucket.")
    started = datetime.now(timezone.utc)
    timer = time.monotonic()
    backup = verify_restore_input(backup_directory, project)
    deployment = restore_deployment(compose, project, operation="Primary restore", primary_allowed=True,
                                    production_allowed=allow_production_restore)
    targets = deployment.targets
    if (database, bucket) != (targets.database, targets.bucket):
        raise RestoreError("Primary database and primary MinIO bucket must be restored together.")
    credentials = primary_application_credentials(compose, deployment)
    validate_dump(compose, targets.postgres, backup.postgres_path)
    source_objects = expected_objects(backup)
    source_bucket = backup.manifest["source_bucket"]
    resources = PrimaryResources(compose, targets, database, bucket, credentials)
    maintenance = PrimaryMaintenance(resources)
    with primary_scratch() as temp:
        scratch = Path(temp.name).resolve()
        readback = scratch / "objects"
        readback.mkdir()
        restore_bind(readback, "/restore-readback")
        resources.prepare_minio_runner(scratch / "minio-network.override.yml")
        with maintenance.hold():
            resources.restore_primary_dump(backup.postgres_path, backup.file_evidence[backup.postgres_path],
                                           recreate=recreate_database, before_start=maintenance.mark_mutation)
            references = database_references(resources)
            require_references(backup.references, references, source_bucket)
            verify_restored_schema(resources, backup.manifest)
            reset_restored_auth_grant_cache(resources)
            resources.restore_objects(backup.minio_path, readback)
            downloaded = {item["path"]: (item["bytes"], item["sha256"]) for item in file_manifest(readback)
                          if item["path"] in source_objects}
            if source_objects != downloaded:
                raise RestoreError("Restored MinIO object size, path or hash does not match the backup.")
            resources.remap_bucket(source_bucket, references)
            require_references(backup.references, database_references(resources), bucket)
            # 写入方恢复前先清理本机读回副本。此前失败时保留原错误，单独报告清理错误。
            temp.cleanup()
            resources.check_maintenance()
            verified_at = time.monotonic()
            maintenance.verified = True
    return restore_evidence(backup, resources, started=started, seconds=verified_at - timer,
                            object_count=len(source_objects), keep=True)


def add_cli_arguments(parser) -> None:
    add_manual_cli_arguments(parser)
    parser.add_argument("--allow-primary-database", action="store_true", required=True)
    parser.add_argument("--allow-primary-bucket", action="store_true", required=True)
    parser.add_argument("--allow-production-restore", action="store_true")
    parser.add_argument("--create-target-database", action="store_true")


def run_cli(parser, args) -> None:
    try:
        compose_file, env_file = (path.resolve(strict=True) for path in (args.compose_file, args.env_file))
        if not compose_file.is_file() or not env_file.is_file():
            raise OSError
    except (OSError, RuntimeError, ValueError):
        parser.exit(2, "Primary restore Compose and environment files must be accessible.\n")
    try:
        evidence = restore_primary(
            Compose(compose_file, env_file), args.backup_directory, args.expected_compose_project,
            database=args.target_database, bucket=args.target_bucket, confirmed=args.confirm_restore,
            allow_primary_database=args.allow_primary_database, allow_primary_bucket=args.allow_primary_bucket,
            allow_production_restore=args.allow_production_restore, recreate_database=args.create_target_database,
        )
    except (BackupError, BackupVerificationError, InitError, RestoreError) as error:
        parser.exit(1, f"{error}\n")
    except OSError:
        parser.exit(1, "Primary restore could not read its backup or write its verification files.\n")
    except KeyboardInterrupt:
        parser.exit(130, "Primary restore was interrupted.\n")
    print(json.dumps(evidence, indent=2))

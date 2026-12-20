"""用合成文件验证 v3 备份在不同平台上的读取与拒绝条件。"""

import hashlib
import io
import json
import os
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest
from datetime import datetime
from pathlib import Path
from unittest.mock import patch

SCRIPTS = Path(__file__).resolve().parent
CLI = SCRIPTS.parents[1] / "cli"
sys.path.insert(0, str(CLI))

import deployment_backup as backup
from backup_verification import BackupVerificationError, verify_backup


class PortableBackupTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.temp = Path(temporary.name)
        self.root = self.temp / "合成 backup"
        self.dump = self.root / "database.dump"
        self.references_path = self.root / "references.json"
        self.manifest_path = self.root / "manifest-fixture.json"
        self.object_key = "tenant/对象.dat"
        self.minio = self.root / "objects"
        self.object_path = self.minio / self.object_key
        self.object_path.parent.mkdir(parents=True)
        self.object_path.write_bytes(b"synthetic-object")
        self.dump.write_bytes(b"synthetic-dump")
        self.reference = {
            "id": "fixture-asset",
            "storage_bucket": "fixture-bucket",
            "storage_key": self.object_key,
            "size_bytes": self.object_path.stat().st_size,
            "hash_sha256": hashlib.sha256(self.object_path.read_bytes()).hexdigest(),
        }
        self.references = {"scope": "active-and-orphan-recovered", "objects": [self.reference]}
        self.write_json(self.references_path, self.references)
        self.manifest = {
            "format_version": 3,
            "created_at": "2026-09-26T00:00:00Z",
            "source_environment": "test",
            "compose_project": "fixture-project",
            "applied_migration_count": 250,
            "schema_version": "000250",
            "postgres_file": self.dump.name,
            "minio_directory": self.minio.name,
            "references_file": self.references_path.name,
            "source_bucket": self.reference["storage_bucket"],
            "maintenance_boundary": "compose-writers-stopped",
            "files": [self.file_entry(path) for path in (self.dump, self.references_path, self.object_path)],
        }
        self.save_manifest()

    @staticmethod
    def write_json(path, document):
        # Windows PowerShell 5 的 Set-Content -Encoding UTF8 会在两个文档中加 BOM。
        path.write_text(json.dumps(document, ensure_ascii=False), encoding="utf-8-sig")

    def file_entry(self, path):
        return {
            "path": str(path.relative_to(self.root)).replace("/", "\\"),
            "bytes": path.stat().st_size,
            "sha256": hashlib.sha256(path.read_bytes()).hexdigest().upper(),
        }

    def save_manifest(self):
        self.write_json(self.manifest_path, self.manifest)

    def save_references(self):
        self.write_json(self.references_path, self.references)
        self.manifest["files"][1] = self.file_entry(self.references_path)
        self.save_manifest()

    def run_cli(self, *options):
        return subprocess.run(
            [sys.executable, "-B", str(CLI / "edugrade_ops.py"), "verify-backup",
             "--backup-directory", str(self.root), *options],
            capture_output=True, text=True, timeout=15, check=False,
        )

    def test_windows_manifest_paths_and_bom_use_same_cli_on_both_hosts(self):
        before = {path: path.read_bytes() for path in self.root.rglob("*") if path.is_file()}
        verification = verify_backup(self.root, expected_environment="TEST", expected_compose_project="fixture-project")
        result = self.run_cli("--expected-environment", "test", "--expected-compose-project", "fixture-project")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout), verification.report())
        self.assertEqual(verification.references, [self.reference])
        self.assertEqual(verification.report(), {
            "valid": True,
            "manifest": str(self.manifest_path.resolve()),
            "postgres_path": str(self.dump.resolve()),
            "minio_path": str(self.minio.resolve()),
            "references_path": str(self.references_path.resolve()),
            "format_version": 3,
            "source_environment": "test",
            "schema_version": "000250",
            "file_count": 3,
            "reference_count": 1,
        })
        self.assertEqual(before, {path: path.read_bytes() for path in self.root.rglob("*") if path.is_file()})

    def test_target_expectations_fail_with_existing_diagnostics(self):
        for field, diagnostic in (("environment", "source environment"), ("compose-project", "Compose project")):
            with self.subTest(field=field):
                result = self.run_cli(f"--expected-{field}", "different-scope")
                self.assertEqual(result.returncode, 1)
                self.assertIn(diagnostic, result.stderr)
                self.assertEqual(result.stdout, "")

    @unittest.skipUnless(os.name == "nt", "Windows PowerShell 5.1 compatibility")
    def test_windows_powershell_wrapper_retains_json_and_failure_diagnostics(self):
        # UTF-8 无 BOM 的中文注释在部分 Windows PowerShell 5.1 环境会影响紧随其后的语句。
        for shell in ("powershell.exe", "pwsh.exe"):
            executable = shutil.which(shell)
            if not executable and shell == "pwsh.exe":
                continue
            with self.subTest(shell=shell):
                self.assertIsNotNone(executable)
                command = [executable, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
                           "-File", str(SCRIPTS / "verify-backup.ps1"), "-BackupDirectory", str(self.root),
                           "-ExpectedEnvironment", "test"]
                result = subprocess.run(command, capture_output=True, timeout=30, check=False)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(json.loads(result.stdout), verify_backup(self.root).report())
                result = subprocess.run(command + ["-ExpectedComposeProject", "other-project"],
                                        capture_output=True, timeout=30, check=False)
                self.assertEqual(result.returncode, 1)
                self.assertIn(b"Backup Compose project does not match ExpectedComposeProject.", result.stderr)
                self.assertEqual(result.stdout, b"")

    def test_manifest_requires_version_maintenance_and_migration_evidence(self):
        for field, invalid, diagnostic in (
            ("format_version", 2, "version is unsupported"),
            ("maintenance_boundary", "unverified", "manifest is incomplete"),
            ("applied_migration_count", 0, "positive applied migration count"),
            ("minio_directory", "nested/objects", "safe single directory name"),
        ):
            with self.subTest(field=field):
                before = self.manifest[field]
                self.manifest[field] = invalid
                self.save_manifest()
                with self.assertRaisesRegex(BackupVerificationError, diagnostic):
                    verify_backup(self.root)
                self.manifest[field] = before

    def test_unsafe_paths_rejected_on_both_hosts(self):
        for path in ("../../database.dump", r"objects\..\database.dump", r"C:database.dump",
                     r"C:\database.dump", r"\\server\database.dump", r"\database.dump", "/database.dump",
                     "database.dump:stream"):
            with self.subTest(path=path):
                self.manifest["postgres_file"] = path
                self.save_manifest()
                with self.assertRaisesRegex(BackupVerificationError, "unsafe path"):
                    verify_backup(self.root)

    def test_duplicate_listings_cannot_use_different_separators(self):
        duplicate = self.file_entry(self.object_path)
        duplicate["path"] = duplicate["path"].replace("\\", "/")
        self.manifest["files"].append(duplicate)
        self.save_manifest()
        with self.assertRaisesRegex(BackupVerificationError, "duplicate files"):
            verify_backup(self.root)

    def test_file_digest_covers_length_and_hash(self):
        original = self.object_path.read_bytes()
        self.object_path.write_bytes(original + b"x")
        with self.assertRaisesRegex(BackupVerificationError, "Backup file size mismatch"):
            verify_backup(self.root)
        self.object_path.write_bytes(b"x" + original[1:])
        with self.assertRaisesRegex(BackupVerificationError, "Backup file hash mismatch"):
            verify_backup(self.root)

    def test_unlisted_files_and_unlisted_dump_fail(self):
        extra_file = self.minio / ".extra"
        extra_file.write_bytes(b"synthetic-unlisted")
        with self.assertRaisesRegex(BackupVerificationError, "files not covered"):
            verify_backup(self.root)
        extra_file.unlink()
        self.manifest["files"].pop(0)
        self.save_manifest()
        with self.assertRaisesRegex(BackupVerificationError, "dump and references must be covered"):
            verify_backup(self.root)

    def test_backup_metadata_cannot_be_part_of_minio_mirror(self):
        self.manifest["postgres_file"] = self.manifest["files"][2]["path"]
        self.save_manifest()
        with self.assertRaisesRegex(BackupVerificationError, "outside the MinIO directory"):
            verify_backup(self.root)

    def test_object_reference_evidence_matches_verified_bytes(self):
        for field, invalid, diagnostic in (
            ("storage_bucket", "other-bucket", "outside the backed-up bucket"),
            ("storage_key", "tenant/missing.dat", "Backup path is missing"),
            ("storage_key", self.object_key.upper(), "Backup path is missing"),
            ("size_bytes", 0, "Referenced object size mismatch"),
            ("hash_sha256", "a" * 64, "Referenced object hash mismatch"),
        ):
            with self.subTest(field=field, invalid=invalid):
                self.references["objects"] = [dict(self.reference, **{field: invalid})]
                self.save_references()
                with self.assertRaisesRegex(BackupVerificationError, diagnostic):
                    verify_backup(self.root)

    def test_reference_array_and_scope_must_be_explicit(self):
        self.references["objects"] = []
        self.save_references()
        self.assertEqual(verify_backup(self.root).report()["reference_count"], 0)
        del self.references["objects"]
        self.save_references()
        with self.assertRaisesRegex(BackupVerificationError, "references must be an array"):
            verify_backup(self.root)
        self.references["scope"] = "active"
        self.save_references()
        with self.assertRaisesRegex(BackupVerificationError, "reference scope is invalid"):
            verify_backup(self.root)

    def test_duplicate_reference_id_fails(self):
        self.references["objects"].append(dict(self.reference))
        self.save_references()
        with self.assertRaisesRegex(BackupVerificationError, "duplicate IDs"):
            verify_backup(self.root)

    def test_duplicate_json_keys_cannot_shadow_verified_fields(self):
        self.manifest["Postgres_file"] = "other.dump"
        self.save_manifest()
        with self.assertRaisesRegex(BackupVerificationError, "manifest is invalid JSON"):
            verify_backup(self.root)

    def test_unlisted_link_to_outside_directory_is_rejected(self):
        outside = self.temp / "outside"
        outside.mkdir()
        (outside / "file.dat").write_bytes(b"synthetic-external")
        link = self.minio / "redirect"
        if os.name == "nt":
            result = subprocess.run(
                ["cmd.exe", "/d", "/c", "mklink", "/J", str(link), str(outside)],
                capture_output=True, timeout=15, check=False,
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            self.addCleanup(link.rmdir)
        else:
            link.symlink_to(outside, target_is_directory=True)
        with self.assertRaisesRegex(BackupVerificationError, "symbolic links or reparse points"):
            verify_backup(self.root)


class BackupDockerFixture:
    project = "isolated-backup"
    pg, minio, api, worker, future, stopped = (str(i) * 64 for i in range(1, 7))
    student, student_stopped = "7" * 64, "8" * 64
    endpoint = "postgres://fixture:synthetic-protected@postgres:5432/source"
    secret_path = "/run/secrets/pg dsn"
    bytes = b"isolated object"

    def __init__(self):
        self.calls = []
        self.services = {
            self.pg: "postgres", self.minio: "minio", self.api: "api-gateway", self.worker: "page-processing-worker",
            self.future: "future-writer", self.stopped: "api-gateway",
        }
        self.initial_writers = [self.api, self.worker, self.future]
        self.running = [self.pg, self.minio, *self.initial_writers]
        self.student_overrides = {}
        self.failure = ""
        self.file_dsn = False
        self.output = None
        self.published_before = []

    def add_student_gateways(self):
        self.services.update({self.student: "student-api-gateway", self.student_stopped: "student-api-gateway"})
        self.initial_writers.append(self.student)
        self.running.append(self.student)

    def getenv(self, container):
        if container == self.pg:
            return {"POSTGRES_DB": "old-db" if self.failure == "database-drift" else "source", "POSTGRES_USER": "fixture"}
        if self.services[container] in {"api-gateway", "student-api-gateway"}:
            values = {
                "EDUGRADE_ENV": "test", "EDUGRADE_FILE_BUCKET": "fixture-bucket",
                "EDUGRADE_MINIO_ENDPOINT": "other-minio:9000" if self.failure == "endpoint-drift" else "minio:9000",
                **({"EDUGRADE_POSTGRES_DSN_FILE": self.secret_path} if self.file_dsn else {"EDUGRADE_POSTGRES_DSN": self.endpoint}),
            }
            return values | self.student_overrides.get(container, {})
        return {}

    def __call__(self, argv, **options):
        self.calls.append(tuple(argv[1:]))
        operation = argv[1]
        stdout = ""
        failed = False
        if operation == "compose" and "config" in argv:
            gateway = self.getenv(self.api) | {"EDUGRADE_MINIO_ENDPOINT": "minio:9000"}
            services = {
                "postgres": {"environment": {"POSTGRES_DB": "source", "POSTGRES_USER": "fixture"}},
                "api-gateway": {"environment": gateway},
                "minio-init": {"image": "minio-tool:fixture", "environment": {"EDUGRADE_FILE_BUCKET": "fixture-bucket",
                                                "EDUGRADE_MINIO_ROOT_USER": "fixture-root", "EDUGRADE_MINIO_ROOT_PASSWORD": "synthetic-protected"}},
            }
            if self.student in self.services:
                services["student-api-gateway"] = {"environment": gateway}
            stdout = json.dumps({"name": self.project, "services": services})
        elif operation == "ps":
            assert f"label={backup.PROJECT_LABEL}={self.project}" in argv
            ids = self.services if "--all" in argv else self.running
            if f"label={backup.SERVICE_LABEL}=api-gateway" in argv:
                ids = [container for container in ids if self.services[container] == "api-gateway"]
            stdout = "\n".join(f"{container}|{self.services[container]}|false" for container in ids)
        elif operation == "inspect":
            stdout = json.dumps([
                {"Id": container, "Name": f"/fixture-{container[:2]}", "Image": f"sha256:{container}",
                 "Config": {"Image": "fixture-image:backup",
                            "Env": [f"{key}={value}" for key, value in self.getenv(container).items()],
                            "Labels": {backup.SERVICE_LABEL: self.services[container],
                                       backup.PROJECT_LABEL: "different-project" if self.failure == "project-drift" else self.project}}}
                for container in argv[2:]
            ])
        elif operation == "image":
            assert argv[2:] == ["inspect", "--", "minio-tool:fixture"]
            failed = self.failure == "tool-image"
        elif operation == "stop":
            assert argv[2:4] == ["--time", "60"]
            self.running = [self.pg, self.minio]
            failed = self.failure == "stop"
        elif operation == "start":
            self.running = [self.pg, self.minio, *argv[2:]]
            failed = self.failure == "restart"
        elif operation == "cp" and argv[2] == "-L":
            secret = self.endpoint if self.failure != "secret-drift" else self.endpoint + "?host=other-db"
            stream = io.BytesIO()
            with tarfile.open(fileobj=stream, mode="w") as archive:
                data = (secret + "\r\n").encode()
                item = tarfile.TarInfo("pg dsn")
                item.size = len(data)
                archive.addfile(item, io.BytesIO(data))
            stdout = stream.getvalue()
        elif operation == "exec":
            assert argv[2] == self.pg
            command = argv[3]
            failed = self.failure == {"pg_dump": "dump", "pg_restore": "dump-list", "cat": "dump-copy"}.get(command)
            if command == "cat":
                assert argv[4].startswith("/tmp/postgres-")
                options["stdout"].write(b"PGDMP\x00\r\n\xff")
            if command == "psql":
                if "schema_migration" in argv[-1]:
                    stdout = "252|000252" if self.failure != "schema" else "0|"
                else:
                    stdout = json.dumps([{"id": "asset-1", "storage_bucket": "fixture-bucket",
                                          "storage_key": "tenant/对象.bin", "size_bytes": len(self.bytes),
                                          "hash_sha256": hashlib.sha256(self.bytes).hexdigest()}])
        elif operation == "compose" and "run" in argv:
            assert argv[argv.index("--project-name") + 1] == self.project
            assert "--no-deps" in argv and "-T" in argv and "EDUGRADE_FILE_BUCKET=fixture-bucket" in argv
            assert argv[argv.index("--pull") + 1] == "never"
            path = argv[argv.index("-v") + 1]
            directory = Path(path.removesuffix(":/backup"))
            assert self.output is None or sorted(self.output.glob("edugrade-*")) == self.published_before
            target = directory / "tenant/对象.bin"
            target.parent.mkdir(parents=True)
            target.write_bytes(self.bytes if self.failure != "object" else b"isolated objecx")
            failed = self.failure == "mirror"
            if self.failure == "writer-reappeared":
                self.running.append(self.future)
        else:
            raise AssertionError(f"Unexpected Docker operation: {operation}")
        result = subprocess.CompletedProcess(argv, int(failed), stdout=stdout, stderr=None)
        if options.get("check"):
            result.check_returncode()
        return result


class PortableBackupCreationTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.compose_path = self.root / "compose.yaml"
        self.env_path = self.root / "fixture.env"
        for path in (self.compose_path, self.env_path):
            path.touch()
        self.output = self.root / "isolated backup"
        self.docker = BackupDockerFixture()

    def create(self, output=None):
        self.docker.output = output or self.output
        self.docker.published_before = sorted(self.docker.output.glob("edugrade-*"))
        compose = backup.Compose(self.compose_path, self.env_path)
        with patch.object(subprocess, "run", self.docker):
            return backup.create_backup(compose, self.docker.output)

    def commands(self, name):
        return [call for call in self.docker.calls if call[0] == name]

    def test_publishes_valid_v3_after_dump_listing_objects_and_stopped_boundary(self):
        directory = self.create()
        verified = verify_backup(directory, expected_environment="test", expected_compose_project=self.docker.project)
        manifest = verified.manifest
        self.assertEqual((manifest["schema_version"], manifest["applied_migration_count"]), ("000252", 252))
        self.assertEqual(manifest["stopped_containers"], self.docker.initial_writers)
        self.assertEqual(len(manifest["images"]), 5)
        self.assertEqual(len(verified.references), 1)
        self.assertEqual(list(self.output.iterdir()), [directory])
        operations = [("exec", call[2]) if call[0] == "exec" else (call[0], "") for call in self.docker.calls]
        self.assertLess(operations.index(("stop", "")), operations.index(("exec", "pg_dump")))
        self.assertLess(operations.index(("exec", "pg_dump")), operations.index(("exec", "pg_restore")))
        self.assertLess(operations.index(("exec", "pg_restore")), operations.index(("exec", "cat")))
        self.assertEqual(verified.postgres_path.read_bytes(), b"PGDMP\x00\r\n\xff")
        self.assertIn(("exec", "rm"), operations)
        self.assertEqual(self.commands("start"), [("start", *self.docker.initial_writers)])

    def test_each_failure_recovers_original_writers_and_leaves_no_published_backup(self):
        for name, diagnostic in (("stop", "Unable to stop"), ("dump", "backup failed"), ("dump-list", "verification failed"),
                                 ("dump-copy", "Copying PostgreSQL backup failed"),
                                 ("mirror", "mirror failed"), ("object", "hash mismatch"), ("schema", "migration evidence"),
                                 ("writer-reappeared", "writers are running")):
            with self.subTest(name=name):
                self.docker = BackupDockerFixture()
                self.docker.failure = name
                with self.assertRaisesRegex((backup.InitError, backup.BackupError, BackupVerificationError), diagnostic):
                    self.create(self.output / name)
                self.assertEqual(self.commands("start"), [("start", *self.docker.initial_writers)])
                self.assertEqual(list((self.output / name).iterdir()), [])
                if name in {"dump", "dump-list", "dump-copy"}:
                    self.assertTrue(any("rm" in call for call in self.commands("exec")))

    def test_project_and_deployed_targets_fail_before_writers_are_touched(self):
        for name, diagnostic in (("project-drift", "Compose project"), ("endpoint-drift", "same MinIO endpoint"), ("tool-image", "not cached"),
                                 ("database-drift", "deployed PostgreSQL database"), ("secret-drift", "deployed gateway PostgreSQL")):
            with self.subTest(name=name):
                self.docker = BackupDockerFixture()
                self.docker.failure = name
                self.docker.file_dsn = name == "secret-drift"
                with self.assertRaisesRegex((backup.BackupError, backup.InitError), diagnostic):
                    self.create()
                self.assertEqual(self.commands("stop") + self.commands("start"), [])
                self.assertFalse(self.output.exists())

    def test_student_backup_stops_and_resumes_only_running_replicas(self):
        self.docker.add_student_gateways()
        directory = self.create()
        manifest = verify_backup(directory).manifest
        self.assertIn(self.docker.student, manifest["stopped_containers"])
        self.assertEqual(self.commands("stop"), [("stop", "--time", "60", *self.docker.initial_writers)])
        self.assertEqual(self.commands("start"), [("start", *self.docker.initial_writers)])

    def test_student_gateway_target_drift_is_rejected_before_backup_stops_writers(self):
        self.docker.add_student_gateways()
        cases = (
            (self.docker.student, {"EDUGRADE_MINIO_ENDPOINT": "other-minio:9000"}, "same MinIO endpoint"),
            (self.docker.student_stopped, {"EDUGRADE_POSTGRES_DSN": self.docker.endpoint + "?host=other-db"},
             "deployed gateway PostgreSQL target"),
        )
        for container, overrides, diagnostic in cases:
            with self.subTest(container=container):
                self.docker.student_overrides = {container: overrides}
                with self.assertRaisesRegex(backup.BackupError, diagnostic):
                    self.create()
                self.assertEqual(self.commands("stop") + self.commands("start"), [])
                self.assertFalse(self.output.exists())

    def test_secret_file_and_same_tick_exports_are_independent(self):
        self.docker.file_dsn = True
        instant = datetime.fromisoformat("2026-12-02T12:00:00+00:00")
        with patch.object(backup, "datetime", wraps=datetime) as clock:
            clock.now.side_effect = lambda tz=None: instant if tz else instant.replace(tzinfo=None)
            first = self.create()
            self.docker = BackupDockerFixture()
            self.docker.file_dsn = True
            second = self.create()
        self.assertNotEqual(first, second)
        self.assertEqual(first.name.rsplit("-", 1)[0], second.name.rsplit("-", 1)[0])
        for directory in (first, second):
            self.assertTrue(verify_backup(directory).report()["valid"])
        self.assertEqual(len([call for call in self.commands("cp") if call[1] == "-L"]), 2)

    def test_restart_failure_preserves_verified_backup_and_reports_manual_recovery(self):
        self.docker.failure = "restart"
        with self.assertRaisesRegex(backup.InitError, "restart the original application containers"):
            self.create()
        backups = list(self.output.iterdir())
        self.assertEqual(len(backups), 1)
        self.assertTrue(verify_backup(backups[0]).report()["valid"])

    @unittest.skipUnless(os.name == "nt", "Windows PowerShell backup wrapper")
    def test_windows_backup_wrapper_rejects_missing_relative_compose_before_docker(self):
        for shell in ("powershell.exe", "pwsh.exe"):
            executable = shutil.which(shell)
            if not executable and shell == "pwsh.exe":
                continue
            with self.subTest(shell=shell):
                result = subprocess.run(
                    [executable, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
                     "-File", str(SCRIPTS / "backup.ps1"), "-ComposeFile", "missing fixture compose.yml",
                     "-EnvFile", str(self.env_path), "-OutputDir", str(self.output)],
                    cwd=self.root, capture_output=True, timeout=25, check=False,
                )
                self.assertEqual(result.returncode, 1)
                self.assertIn(b"Backup Compose, environment and output paths must be accessible.", result.stderr)
                self.assertFalse(self.output.exists())

    @unittest.skipIf(os.name == "nt", "Linux Shell backup wrapper")
    def test_linux_backup_wrapper_resolves_cli_and_rejects_missing_compose_before_docker(self):
        result = subprocess.run(
            ["sh", str(SCRIPTS / "backup.sh"), "--compose-file", "missing fixture compose.yml",
             "--env-file", str(self.env_path), "--output-dir", str(self.output)],
            cwd=self.root, capture_output=True, timeout=15, check=False,
        )
        self.assertEqual(result.returncode, 2)
        self.assertIn(b"Backup Compose, environment and output paths must be accessible.", result.stderr)
        self.assertFalse(self.output.exists())


if __name__ == "__main__":
    unittest.main()

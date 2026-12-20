"""隔离恢复的本地证据、Docker 目标与清理归属回归。"""

import base64
import hashlib
import io
import json
import re
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest.mock import patch
from uuid import UUID

CLI = Path(__file__).resolve().parents[2] / "cli"
sys.path.insert(0, str(CLI))

from backup_verification import BackupVerificationError
from deployment_init import Compose, InitError
from deployment_restore import (
    AUTH_GRANT_CACHE_RESET,
    REMAP_TEMPLATE,
    RestoreError,
    prepare_restore_drill,
    restore_drill,
    restore_manual,
)
from deployment_restore_primary import APPLICATION_KEYS, restore_primary
from edugrade_ops import main

PROJECT = "isolated-target"
POSTGRES = "a" * 64
MINIO = "b" * 64
GATEWAY = "c" * 64
REPLACEMENT = "d" * 64
NETWORK = "e" * 64
WRITER = "f" * 64
STUDENT_GATEWAY = "8" * 64
SECRET = "synthetic-recovery-secret-must-not-appear"
APP_KEY = "fixture-application"
APP_SECRET = "synthetic-application-secret-must-not-appear"
DUMP = b"PGDMP\x00\r\n\x1a\xff synthetic archive"
OBJECT = b"fixture object bytes"
OBJECT_KEY = "tenant/private.dat"
ASSET_ID = "00000000-0000-4000-8000-000000000001"
MANUAL_DATABASE = "Restore_fixture_1"
MANUAL_BUCKET = "restore-fixture-1"
NATIVE_POPEN = subprocess.Popen


class RestoreDrillTest(unittest.TestCase):
    def setUp(self):
        temporary = self.enterContext(tempfile.TemporaryDirectory(prefix="restore drill fixture "))
        self.root = Path(temporary)
        self.backup = self.root / "backup"
        self.backup.mkdir()
        object_file = self.backup / "objects" / OBJECT_KEY
        object_file.parent.mkdir(parents=True)
        object_file.write_bytes(OBJECT)
        self.dump = self.backup / "source.dump"
        self.dump.write_bytes(DUMP)
        references = self.backup / "references.json"
        self.reference = {"id": ASSET_ID, "storage_bucket": "source-bucket", "storage_key": OBJECT_KEY,
                          "size_bytes": len(OBJECT), "hash_sha256": hashlib.sha256(OBJECT).hexdigest()}
        references.write_text(json.dumps({"scope": "active-and-orphan-recovered", "objects": [self.reference]}),
                              encoding="utf-8-sig")
        evidence = [{"path": path.relative_to(self.backup).as_posix(), "bytes": path.stat().st_size,
                     "sha256": hashlib.sha256(path.read_bytes()).hexdigest()} for path in (self.dump, references, object_file)]
        (self.backup / "manifest-fixture.json").write_text(json.dumps({
            "format_version": 3, "created_at": "2026-12-02T00:00:00Z", "source_environment": "test",
            "compose_project": "source-backup", "applied_migration_count": 1, "schema_version": "000001",
            "postgres_file": self.dump.name, "minio_directory": "objects", "references_file": references.name,
            "source_bucket": "source-bucket", "maintenance_boundary": "compose-writers-stopped", "files": evidence,
        }), encoding="utf-8")
        self.compose = Compose(self.root / "test compose.yml", self.root / "test deployment.env")
        self.compose_file = self.root / "test compose.yml"
        self.env_file = self.root / "test deployment.env"
        self.compose_file.write_text("services: {}\n", encoding="utf-8")
        self.env_file.touch()
        self.postgres_id = POSTGRES
        self.minio_id = MINIO
        self.network_name = PROJECT + "_default"
        self.network_labels = {"com.docker.compose.project": PROJECT, "com.docker.compose.network": "default"}
        self.external_network = False
        self.tool_overrides = {}
        self.ignore_override = False
        self.arbitrary_postgres_environment = {}
        self.replace_archive = False
        self.remove_archive_on_stop = False
        self.restore_input = self.root / "restore bytes in container.bin"
        self.minio_running = True
        self.minio_oneoff = False
        self.project = PROJECT
        self.live_project = PROJECT
        self.environment = "test"
        self.primary_db = "target_db"
        self.deployed_db = "target_db"
        self.primary_bucket = "primary-bucket"
        self.gateway_overrides = {}
        self.deployed_gateway_overrides = {}
        self.student_gateway_running = None
        self.deployed_student_overrides = {}
        self.student_gateway_overrides = {}
        self.named_targets = None
        self.primary_mode = False
        self.writers = []
        self.writer_reappears_after = ""
        self.tool_app_key = APP_KEY
        self.live_minio_env = {"MINIO_ROOT_USER": "root"}
        self.root_file_result = "missing\n"
        self.dsn_template = f"postgresql://fixture:{SECRET}@postgres:5432/"
        self.dsn_file = ""
        self.failures = set()
        self.calls = []
        self.operations = []
        self.remapped = ""
        self.actual_schema = "1|000001"
        self.readback_script = ""
        self.enterContext(patch.object(subprocess, "run", side_effect=self.docker))
        self.enterContext(patch.object(subprocess, "Popen", side_effect=self.popen_restore))

    def docker(self, argv, **options):
        self.assertEqual(argv[0], "docker")
        command = tuple(argv[1:])
        self.calls.append(command)
        self.assertEqual(options["cwd"], self.root)
        self.assertEqual(options["stderr"], subprocess.DEVNULL)
        self.assertNotIn(SECRET, " ".join(command))
        self.assertNotIn(APP_SECRET, " ".join(command))
        output = ""
        operation = ""
        if command[-3:] == ("config", "--format", "json"):
            tool = {"environment": {"EDUGRADE_FILE_BUCKET": self.primary_bucket, "EDUGRADE_MINIO_ROOT_USER": "root",
                                    "EDUGRADE_MINIO_ROOT_PASSWORD": SECRET, APPLICATION_KEYS[0]: self.tool_app_key,
                                    APPLICATION_KEYS[1]: APP_SECRET},
                    "image": "fixture-mc", "networks": {"default": None}, **self.tool_overrides}
            if command.count("-f") == 2:
                override = Path(command[command.index("-f", command.index("-f") + 1) + 1]).read_text(encoding="utf-8")
                self.assertIn(f"network_mode: container:{MINIO}\n", override)
                self.assertIn("networks: !reset null", override)
                if not self.ignore_override:
                    tool["network_mode"] = f"container:{MINIO}"
                    del tool["networks"]
            services = {
                "postgres": {"environment": {"POSTGRES_DB": self.primary_db, "POSTGRES_USER": "fixture"}},
                "api-gateway": {"environment": self.gateway_environment(self.primary_db) | self.gateway_overrides},
                "minio": {"networks": {"default": None}}, "minio-init": tool,
            }
            if self.student_gateway_running is not None and command[command.index("--profile") + 1] == "*":
                services["student-api-gateway"] = {"environment": self.gateway_environment(self.primary_db) | self.student_gateway_overrides}
            output = json.dumps({"name": self.project, "networks": {"default": {
                "name": self.network_name, "external": self.external_network,
            }}, "services": services})
        elif command[0] == "ps":
            self.assertIn(f"label=com.docker.compose.project={PROJECT}", command)
            if "--all" in command:
                output = f"{GATEWAY}|api-gateway|False"
                if self.student_gateway_running is not None and "label=com.docker.compose.service=api-gateway" not in command:
                    output += f"\n{STUDENT_GATEWAY}|student-api-gateway|False"
            else:
                output = f"{self.postgres_id}|postgres|False\n{self.minio_id}|minio|{self.minio_oneoff}"
                if GATEWAY in self.writers:
                    output += f"\n{GATEWAY}|api-gateway|False"
                if WRITER in self.writers:
                    output += f"\n{WRITER}|future-writer|False"
                if STUDENT_GATEWAY in self.writers:
                    output += f"\n{STUDENT_GATEWAY}|student-api-gateway|False"
        elif command[0] == "inspect":
            output = json.dumps([self.details(container) for container in command[1:]])
        elif command == ("network", "inspect", NETWORK):
            output = json.dumps([{"Id": NETWORK, "Name": self.network_name, "Driver": "bridge", "Scope": "local",
                                  "Labels": self.network_labels, "Containers": {self.minio_id: {}}}])
        elif command[:3] == ("image", "inspect", "--"):
            operation = "image-inspect"
        elif command[0] == "stop":
            self.assertEqual(command[1:3], ("--time", "60"))
            self.assertEqual(command[3:], tuple(self.original_writers()))
            self.writers = [WRITER] if "stop" in self.failures else []
            if self.remove_archive_on_stop:
                self.dump.unlink()
            operation = "stop"
        elif command[0] == "start":
            self.assertEqual(command[1:], tuple(self.original_writers()))
            if "start" not in self.failures:
                self.writers = list(command[1:])
            operation = "start"
        elif command[:4] == ("exec", MINIO, "/bin/sh", "-ec"):
            self.assertIn('test -f "$1" && test -r "$1"', command[4])
            self.assertEqual(command[5:], ("--", self.live_minio_env["MINIO_ROOT_USER_FILE"]))
            output = self.root_file_result
            operation = "root-file"
        elif command[:2] == ("exec", "-i") and command[-2:] == ("pg_restore", "--list"):
            self.assertEqual(command[2], POSTGRES)
            self.assertEqual(options["stdin"].read(), DUMP)
            self.assertEqual(options["stdout"], subprocess.DEVNULL)
            if self.replace_archive:
                self.dump.write_bytes(DUMP[:-1] + b"X")
            operation = "dump-list"
        elif command[:4] == ("exec", "-i", POSTGRES, "psql"):
            self.assertIn("/var/run/postgresql", command)
            sql = options["input"].decode("utf-8")
            self.assertIn("IN ACCESS EXCLUSIVE MODE", sql)
            encoded = re.search(r"decode\('([A-Za-z0-9+/=]+)','base64'\)", sql).group(1)
            self.assertEqual(json.loads(base64.b64decode(encoded)), [self.reference])
            self.remapped = re.search(r"UPDATE public\.file_asset SET storage_bucket='([^']+)'", sql).group(1)
            operation = "remap"
        elif command[:3] == ("exec", POSTGRES, "psql"):
            query = command[-1]
            if "json_agg" in query:
                reference = dict(self.reference)
                if self.remapped:
                    reference["storage_bucket"] = self.remapped
                if "wrong-reference" in self.failures:
                    reference["storage_key"] = "different.bin"
                output = json.dumps([reference])
                operation = "references"
            elif "$restore_grant_cache$" in query:
                self.assertIn("ON_ERROR_STOP=1", command)
                self.assertEqual(query, AUTH_GRANT_CACHE_RESET.read_text(encoding="utf-8"))
                if self.primary_mode:
                    self.assertEqual(self.writers, [])
                if self.named_targets:
                    self.assertEqual(command[command.index("-d") + 1], self.named_targets[0])
                output = "" if "grant-reset-unconfirmed" in self.failures else "DO"
                operation = "grant-reset"
            elif "schema_migration" in query:
                output = self.actual_schema
                operation = "ledger"
            else:
                self.assertIn("SELECT CASE", query)
                output = "0" if "invariant" in self.failures else "1"
                operation = "invariants"
        elif command[0] == "exec":
            self.assertEqual(command[1], POSTGRES)
            self.assertIn("/var/run/postgresql", command)
            operation = command[2]
            if operation in {"createdb", "dropdb"} and self.named_targets:
                self.assertEqual(command[-1], self.named_targets[0])
        elif command[0] == "compose" and "run" in command:
            self.assertIn("--no-deps", command)
            self.assertIn("--project-name", command)
            self.assertEqual(command.count("-f"), 2)
            override = Path(command[command.index("-f", command.index("-f") + 1) + 1]).read_text(encoding="utf-8")
            self.assertIn(f"network_mode: container:{MINIO}\n", override)
            self.assertIn(PROJECT, command)
            self.assertEqual(command[-2], "--")
            if self.named_targets:
                self.assertEqual(command[-1], self.named_targets[1])
            else:
                self.assertRegex(command[-1], r"^edugrade-restore-drill-[a-f0-9]{32}$")
            action = command[-3]
            self.assertIn("MC_RESOLVE=minio:9000=127.0.0.1", action)
            self.assertIn("unset MC_HOST_edugrade MC_CONFIG_ENV_FILE", action)
            self.assertIn("unset HTTP_PROXY", action)
            self.assertIn("--path on", action)
            if 'mc mb --ignore-existing "edugrade/$1"' in action:
                self.assertTrue(self.primary_mode)
                operation = "primary-bucket"
            elif 'mc mb "edugrade/$1"' in action:
                self.assertNotIn("--ignore-existing", action)
                operation = "bucket-create"
            elif 'mc rb --force "edugrade/$1"' in action:
                self.assertIn('mc rb --force "edugrade/$1"', action)
                operation = "bucket-remove"
            elif "mc mirror --overwrite /restore-source" in action:
                position = command.index("-v") + 1
                self.assertEqual(command[position], f"{self.backup / 'objects'}:/restore-source:ro")
                self.assertNotIn("--remove", action)
                operation = "mirror"
            elif 'mc mirror "edugrade/$1" /restore-readback' in action:
                self.readback_script = action
                if sys.platform == "linux":
                    self.assertIn('chown -R "$owner" /restore-readback', action)
                volume = command[command.index("-v") + 1]
                directory = Path(volume.removesuffix(":/restore-readback")) / OBJECT_KEY
                directory.parent.mkdir(parents=True)
                directory.write_bytes(OBJECT if "wrong-object" not in self.failures else b"different bytes!")
                if self.primary_mode:
                    self.assertIn(APPLICATION_KEYS[0], action)
                    self.assertIn(APPLICATION_KEYS[1], action)
                    self.assertNotIn("EDUGRADE_MINIO_ROOT_USER", action)
                    self.assertEqual(options["env"][APPLICATION_KEYS[0]], APP_KEY)
                    self.assertEqual(options["env"][APPLICATION_KEYS[1]], APP_SECRET)
                    (directory.parent / "preexisting-extra.dat").write_bytes(b"retained object")
                operation = "readback"
            else:
                self.fail(f"Unexpected MinIO action {action}")
        else:
            self.fail(f"Unexpected Docker operation {command}")
        if operation:
            self.operations.append(operation)
            if operation == self.writer_reappears_after:
                self.writers = [WRITER]
        if operation in self.failures and operation != "invariant":
            if options.get("check"):
                raise subprocess.CalledProcessError(1, argv, output=SECRET, stderr=SECRET)
            return subprocess.CompletedProcess(argv, 1, SECRET, SECRET)
        return subprocess.CompletedProcess(argv, 0, output, "")

    def popen_restore(self, argv, **options):
        self.assertEqual(tuple(argv[:5]), ("docker", "exec", "-i", POSTGRES, "pg_restore"))
        self.assertIn("/var/run/postgresql", argv)
        self.assertIn("--single-transaction", argv)
        self.assertNotIn("--create", argv)
        self.assertEqual("--clean" in argv and "--if-exists" in argv, self.primary_mode)
        if self.primary_mode:
            self.assertEqual(self.writers, [])
        if self.named_targets:
            self.assertEqual(argv[argv.index("-d") + 1], self.named_targets[0])
        self.assertEqual(options["stdin"], subprocess.PIPE)
        self.assertEqual(options["stderr"], subprocess.DEVNULL)
        self.operations.append("restore")
        # 真实子进程读 stdin.buffer，验证 Windows/Linux 的实际管道字节。只有 Docker 接收方被替换。
        receiver = "import sys; from pathlib import Path; Path(sys.argv[1]).write_bytes(sys.stdin.buffer.read())"
        return NATIVE_POPEN([sys.executable, "-B", "-c", receiver, str(self.restore_input)], **options)

    def gateway_environment(self, database):
        return {
            "EDUGRADE_ENV": self.environment, "EDUGRADE_FILE_BUCKET": self.primary_bucket,
            "EDUGRADE_MINIO_ENDPOINT": "minio:9000",
            APPLICATION_KEYS[0]: APP_KEY, APPLICATION_KEYS[1]: APP_SECRET,
            "EDUGRADE_POSTGRES_DSN": "" if self.dsn_file else self.dsn_template + database,
            "EDUGRADE_POSTGRES_DSN_FILE": self.dsn_file,
        }

    def details(self, container):
        if container == self.postgres_id:
            name, environment = "postgres", {"POSTGRES_DB": self.primary_db, "POSTGRES_USER": "fixture",
                                               **self.arbitrary_postgres_environment}
        elif container == self.minio_id:
            name, environment = "minio", self.live_minio_env
        elif container == WRITER:
            name, environment = "future-writer", {}
        elif container == STUDENT_GATEWAY:
            name = "student-api-gateway"
            environment = self.gateway_environment(self.deployed_db) | self.deployed_student_overrides
        else:
            name = "api-gateway"
            environment = self.gateway_environment(self.deployed_db) | self.deployed_gateway_overrides
        return {
            "Id": container,
            "State": {"Running": name == "postgres" or (name == "minio" and self.minio_running) or container in self.writers},
            "NetworkSettings": {"Networks": {self.network_name: {"NetworkID": NETWORK}}},
            "Config": {
                "Env": [f"{key}={value}" for key, value in environment.items()],
                "Labels": {"com.docker.compose.project": self.live_project, "com.docker.compose.service": name,
                           "com.docker.compose.oneoff": str(name == "minio" and self.minio_oneoff)},
            },
        }

    def prepare(self, project=PROJECT):
        return prepare_restore_drill(self.compose, self.backup, project)

    def prepared_resources(self):
        _, resources = self.prepare()
        resources.prepare_minio_runner(self.root / "minio override.yml")
        return resources

    def assert_no_mutation(self):
        for command in self.calls:
            self.assertFalse({"createdb", "dropdb", "run", "start", "stop"}.intersection(command), command)

    def drill(self, *, keep=False):
        return restore_drill(self.compose, self.backup, PROJECT, keep=keep)

    def manual(self, *, database=MANUAL_DATABASE, bucket=MANUAL_BUCKET, confirmed=True):
        self.named_targets = database, bucket
        return restore_manual(self.compose, self.backup, PROJECT, database=database, bucket=bucket,
                              confirmed=confirmed)

    def original_writers(self):
        return [GATEWAY, WRITER, STUDENT_GATEWAY] if self.student_gateway_running else [GATEWAY, WRITER]

    def configure_primary(self):
        self.primary_mode = True
        self.writers = self.original_writers()
        self.named_targets = self.primary_db, self.primary_bucket

    def primary(self, **kwargs):
        self.configure_primary()
        arguments = {"database": self.primary_db, "bucket": self.primary_bucket, "confirmed": True,
                     "allow_primary_database": True, "allow_primary_bucket": True}
        return restore_primary(self.compose, self.backup, PROJECT, **(arguments | kwargs))

    def test_corrupt_package_fails_without_any_docker_call(self):
        self.dump.write_bytes(b"tampered")
        with self.assertRaises(BackupVerificationError):
            self.prepare()
        self.assertEqual(self.calls, [])

    def test_requires_a_valid_target_project_before_docker(self):
        with self.assertRaisesRegex(RestoreError, "must name a Compose project"):
            self.prepare("*")
        self.assertEqual(self.calls, [])

    def test_source_project_can_differ_from_verified_target_project(self):
        backup, resources = self.prepare()
        self.assertEqual(backup.manifest["compose_project"], "source-backup")
        self.assertEqual(resources.deployment.project, PROJECT)
        self.assertEqual(self.calls[-1], ("exec", "-i", POSTGRES, "pg_restore", "--list"))
        self.assertFalse(resources.database_created)
        self.assertFalse(resources.bucket_created)
        self.assert_no_mutation()

    def test_conflicting_config_or_live_project_is_rejected_before_dump(self):
        self.project = "other"
        with self.assertRaisesRegex(RestoreError, "does not match ExpectedComposeProject"):
            self.prepare()
        self.assertEqual(len(self.calls), 1)
        self.calls.clear()
        self.project = PROJECT
        self.live_project = "other"
        with self.assertRaisesRegex(ValueError, "belong to the backup Compose project"):
            self.prepare()
        self.assertFalse(any("pg_restore" in command for command in self.calls))
        self.assert_no_mutation()

    def test_hidden_primary_dsn_on_stopped_gateway_is_rejected(self):
        self.deployed_db = "other"
        with self.assertRaisesRegex(RestoreError, "deployed gateway PostgreSQL target"):
            self.prepare()
        self.assert_no_mutation()
        self.dsn_file = "/run/secrets/fixture"
        with (
            patch("deployment_backup.read_deployed_dsn", return_value=self.dsn_template + "other") as read_file,
            self.assertRaisesRegex(RestoreError, "deployed gateway PostgreSQL target"),
        ):
            self.prepare()
        read_file.assert_called_once_with(self.compose, GATEWAY, self.dsn_file)
        self.assert_no_mutation()

    def test_production_or_oneoff_destination_cannot_enter_drill(self):
        self.environment = "production"
        with self.assertRaisesRegex(RestoreError, "refuses a production environment"):
            self.prepare()
        self.environment = "test"
        for running, oneoff in ((False, False), (True, True)):
            self.minio_running, self.minio_oneoff = running, oneoff
            with self.assertRaisesRegex(RestoreError, "running minio service container"):
                self.prepare()
        self.assert_no_mutation()

    def test_dump_parser_failure_is_redacted_and_blocks_creates(self):
        self.failures = {"dump-list"}
        with self.assertRaises(RestoreError) as failure:
            self.prepare()
        self.assertEqual(str(failure.exception), "PostgreSQL dump validation failed.")
        self.assert_no_mutation()

    def test_even_generated_target_cannot_equal_live_primary_bucket(self):
        suffix = UUID(int=0)
        self.primary_bucket = f"edugrade-restore-drill-{suffix.hex}"
        with (
            patch("deployment_restore.uuid.uuid4", return_value=suffix),
            self.assertRaisesRegex(RestoreError, "requires an isolated database and bucket"),
        ):
            self.prepare()
        self.assertFalse(any("pg_restore" in command for command in self.calls))
        self.assert_no_mutation()

    def test_database_collision_is_never_cleaned(self):
        resources = self.prepared_resources()
        self.failures = {"createdb"}
        with self.assertRaisesRegex(InitError, "unused target name"):
            resources.create_database()
        self.assertFalse(resources.database_created)
        self.assertEqual(resources.cleanup(), ())
        self.assertFalse(any("dropdb" in command or "run" in command for command in self.calls))

    def test_bucket_collision_cleans_only_the_owned_database(self):
        resources = self.prepared_resources()
        resources.create_database()
        self.failures = {"bucket-create"}
        with self.assertRaisesRegex(InitError, "unused target name"):
            resources.create_bucket()
        self.assertFalse(resources.bucket_created)
        self.assertEqual(resources.cleanup(), ())
        self.assertTrue(any("dropdb" in command for command in self.calls))
        self.assertEqual(sum("run" in command for command in self.calls), 1)

    def test_cleanup_attempts_both_resources_when_one_fails(self):
        resources = self.prepared_resources()
        resources.create_database()
        resources.create_bucket()
        self.failures = {"dropdb"}
        failures = resources.cleanup()
        self.assertEqual(len(failures), 1)
        self.assertIn("database", failures[0].lower())
        self.assertNotIn(SECRET, failures[0])
        self.assertTrue(resources.database_created)
        self.assertFalse(resources.bucket_created)
        self.assertEqual(sum("run" in command for command in self.calls), 2)
        self.failures.clear()
        self.assertEqual(resources.cleanup(), ())
        self.assertFalse(resources.database_created)

    def test_minio_replacement_blocks_bucket_cleanup(self):
        resources = self.prepared_resources()
        resources.create_database()
        resources.create_bucket()
        self.minio_id = REPLACEMENT
        self.assertRegex(resources.cleanup()[0], "original minio container changed")
        self.assertFalse(resources.database_created)
        self.assertTrue(resources.bucket_created)
        self.assertEqual(sum("run" in command for command in self.calls), 1)

    def test_complete_cli_emits_one_evidence_document_after_cleanup(self):
        cli = ["edugrade_ops.py", "restore-drill", "--backup-directory", str(self.backup), "--compose-file",
               str(self.compose_file), "--env-file", str(self.env_file), "--expected-compose-project", PROJECT]
        output, diagnostics = io.StringIO(), io.StringIO()
        with patch.object(sys, "argv", cli), redirect_stdout(output), redirect_stderr(diagnostics):
            main()
        evidence = json.loads(output.getvalue())
        self.assertEqual(diagnostics.getvalue(), "")
        self.assertEqual(evidence["cleanup"], "removed")
        self.assertEqual(evidence["mode"], "logical-snapshot")
        self.assertTrue(evidence["succeeded"])
        self.assertTrue(evidence["reference_bytes_and_hashes_verified"])
        self.assertEqual(evidence["object_count"], 1)
        self.assertEqual(evidence["verified_file_references"], 1)
        self.assertEqual(evidence["schema_version"], "000001")
        self.assertEqual(evidence["applied_migration_count"], 1)
        self.assertEqual(evidence["source_compose_project"], "source-backup")
        self.assertEqual(evidence["target_compose_project"], PROJECT)
        self.assertGreaterEqual(evidence["recovery_seconds"], 0)
        self.assertEqual(evidence["bucket"], self.remapped)
        self.assertEqual(self.restore_input.read_bytes(), DUMP)
        self.assertEqual(self.operations, ["image-inspect", "dump-list", "createdb", "restore", "references", "ledger", "grant-reset",
                                           "bucket-create", "mirror", "readback", "remap", "references",
                                           "invariants", "invariants", "invariants", "invariants",
                                           "dropdb", "bucket-remove"])

    def test_same_length_replacement_after_list_is_rejected_before_minio(self):
        self.replace_archive = True
        with self.assertRaisesRegex(RestoreError, "bytes sent to restore do not match the verified backup"):
            self.drill()
        self.assertEqual(self.restore_input.read_bytes(), DUMP[:-1] + b"X")
        self.assertEqual(self.operations[-2:], ["restore", "dropdb"])
        self.assertNotIn("bucket-create", self.operations)

    def test_extra_hosts_external_and_foreign_networks_fail_before_database_creation(self):
        for mode in ("extra-hosts", "external", "foreign", "network-mode"):
            with self.subTest(mode=mode):
                self.tool_overrides = {"extra_hosts": {"minio": ["192.0.2.19"]}} if mode == "extra-hosts" else {}
                if mode == "network-mode":
                    self.tool_overrides = {"network_mode": "container:foreign-minio"}
                self.external_network = mode == "external"
                self.network_labels["com.docker.compose.project"] = "foreign" if mode == "foreign" else PROJECT
                with self.assertRaisesRegex(RestoreError, "project-owned private network without DNS overrides"):
                    self.prepare()
                self.assert_no_mutation()

    def test_ignored_compose_namespace_override_fails_before_createdb(self):
        self.ignore_override = True
        with self.assertRaisesRegex(RestoreError, "Cannot pin the MinIO recovery tool"):
            self.drill()
        self.assert_no_mutation()

    def test_postgres_hostaddr_redirect_fails_before_createdb(self):
        self.arbitrary_postgres_environment = {"PGHOSTADDR": "192.0.2.11"}
        with self.assertRaisesRegex(RestoreError, "cannot override the deployed PostgreSQL connection target"):
            self.drill()
        self.assert_no_mutation()

    def test_matching_count_with_wrong_schema_version_cannot_create_bucket(self):
        self.actual_schema = "1|000002"
        with self.assertRaisesRegex(RestoreError, "schema history validation failed"):
            self.drill()
        self.assertNotIn("bucket-create", self.operations)
        self.assertEqual(self.operations[-1], "dropdb")

    def test_object_corruption_blocks_remapping_and_cleans_both_targets(self):
        self.failures = {"wrong-object"}
        with self.assertRaisesRegex(RestoreError, "MinIO object size, path or hash"):
            self.drill()
        self.assertNotIn("remap", self.operations)
        self.assertEqual(self.operations[-2:], ["dropdb", "bucket-remove"])

    def test_unexpected_database_reference_blocks_bucket_creation(self):
        self.failures = {"wrong-reference"}
        with self.assertRaisesRegex(RestoreError, "file references differ from the backup"):
            self.drill()
        self.assertNotIn("bucket-create", self.operations)
        self.assertEqual(self.operations[-1], "dropdb")

    def test_linux_readback_keeps_downloaded_files_owned_by_mount_owner(self):
        with patch("deployment_restore.sys.platform", "linux"):
            self.drill()
        self.assertIn("owner=$(stat -c '%u:%g' /restore-readback)", self.readback_script)
        self.assertIn('chown -R "$owner" /restore-readback', self.readback_script)
        self.assertIn('exit "$status"', self.readback_script)

    def test_primary_error_is_retained_with_secondary_cleanup_warning(self):
        self.failures = {"mirror", "dropdb"}
        warnings = io.StringIO()
        with (
            redirect_stderr(warnings),
            self.assertRaisesRegex(InitError, "MinIO isolated restore failed."),
        ):
            self.drill()
        self.assertIn("cleanup failed", warnings.getvalue())
        self.assertNotIn(SECRET, warnings.getvalue())
        self.assertEqual(self.operations[-2:], ["dropdb", "bucket-remove"])

    def test_failure_after_mutation_suppresses_evidence_and_can_keep_owned_targets(self):
        self.failures = {"invariant"}
        warnings = io.StringIO()
        with (
            redirect_stderr(warnings),
            self.assertRaisesRegex(RestoreError, "database invariant failed: tenant_exists"),
        ):
            self.drill(keep=True)
        self.assertIn("retained created resources", warnings.getvalue())
        self.assertNotIn("dropdb", self.operations)
        self.assertNotIn("bucket-remove", self.operations)

    def test_successful_verification_does_not_hide_failed_cleanup(self):
        self.failures = {"dropdb"}
        with self.assertRaisesRegex(RestoreError, "cleanup failed"):
            self.drill()
        self.assertEqual(self.operations[-2:], ["dropdb", "bucket-remove"])

    def test_verified_resources_can_be_kept_without_cleanup(self):
        evidence = self.drill(keep=True)
        self.assertEqual(evidence["cleanup"], "retained")
        self.assertNotIn("dropdb", self.operations)
        self.assertNotIn("bucket-remove", self.operations)

    def test_manual_cli_requires_confirmation_and_retains_verified_named_targets(self):
        cli = ["edugrade_ops.py", "restore", "--backup-directory", str(self.backup), "--compose-file",
               str(self.compose_file), "--env-file", str(self.env_file), "--expected-compose-project", PROJECT,
               "--target-database", MANUAL_DATABASE, "--target-bucket", MANUAL_BUCKET]
        with (
            patch.object(sys, "argv", cli), redirect_stderr(io.StringIO()) as missing_confirmation,
            self.assertRaises(SystemExit) as error,
        ):
            main()
        self.assertEqual(error.exception.code, 2)
        self.assertIn("--confirm-restore", missing_confirmation.getvalue())
        self.assertEqual(self.calls, [])

        self.named_targets = MANUAL_DATABASE, MANUAL_BUCKET
        with (
            patch.object(sys, "argv", [*cli, "--confirm-restore"]),
            redirect_stdout(io.StringIO()) as output, redirect_stderr(io.StringIO()) as diagnostics,
        ):
            main()
        evidence = json.loads(output.getvalue())
        self.assertEqual(diagnostics.getvalue(), "")
        self.assertEqual((evidence["database"], evidence["bucket"]), self.named_targets)
        self.assertEqual(evidence["cleanup"], "retained")
        self.assertTrue(evidence["reference_bytes_and_hashes_verified"])
        self.assertEqual(self.restore_input.read_bytes(), DUMP)
        self.assertEqual(self.remapped, MANUAL_BUCKET)
        self.assertEqual(self.operations, ["image-inspect", "dump-list", "createdb", "restore", "references",
                                           "ledger", "grant-reset", "bucket-create", "mirror", "readback", "remap", "references"])
        self.assertFalse(any({"stop", "start"}.intersection(command) for command in self.calls))

    def test_manual_confirmation_names_and_manifest_are_checked_before_docker(self):
        for kwargs, message in (({"confirmed": False}, "confirm-restore"),
                                ({"database": "invalid;name"}, "PostgreSQL identifier"),
                                ({"bucket": "UPPERCASE"}, "valid S3 bucket")):
            with self.subTest(kwargs=kwargs), self.assertRaisesRegex(RestoreError, message):
                self.manual(**kwargs)
        self.dump.write_bytes(b"tampered")
        with self.assertRaises(BackupVerificationError):
            self.manual()
        self.assertEqual(self.calls, [])

    def test_manual_rejects_each_primary_target_and_production_before_creates(self):
        for kwargs in ({"database": self.primary_db}, {"bucket": self.primary_bucket}):
            with self.subTest(kwargs=kwargs), self.assertRaisesRegex(RestoreError, "isolated database and bucket"):
                self.manual(**kwargs)
        self.environment = "prod"
        with self.assertRaisesRegex(RestoreError, "Manual restore refuses a production environment"):
            self.manual()
        self.assert_not_dump_validated()

    def test_manual_rejects_configured_and_live_minio_endpoints_and_tls(self):
        for overrides in (self.gateway_overrides, self.deployed_gateway_overrides):
            for key, value in (("EDUGRADE_MINIO_ENDPOINT", "elsewhere:9000"), ("EDUGRADE_MINIO_USE_SSL", "true")):
                with self.subTest(active=overrides is self.deployed_gateway_overrides, key=key):
                    overrides[key] = value
                    with self.assertRaisesRegex(RestoreError, "same MinIO endpoint and TLS mode"):
                        self.manual()
                    overrides.clear()
        self.assert_not_dump_validated()

    def assert_not_dump_validated(self):
        self.assertNotIn("dump-list", self.operations)
        self.assert_no_mutation()

    def test_manual_uses_the_source_bucket_name_when_it_is_an_unused_isolated_target(self):
        evidence = self.manual(bucket=self.reference["storage_bucket"])
        self.assertEqual(evidence["bucket"], self.reference["storage_bucket"])
        self.assertNotIn("remap", self.operations)
        self.assertEqual(self.operations[-1], "references")

    def test_manual_database_collision_does_not_claim_or_modify_existing_resources(self):
        self.failures = {"createdb"}
        with redirect_stderr(io.StringIO()) as diagnostics, self.assertRaisesRegex(InitError, "unused target name"):
            self.manual()
        self.assertEqual(self.operations[-1], "createdb")
        self.assertEqual(diagnostics.getvalue(), "")

    def test_manual_bucket_collision_retains_only_the_confirmed_database(self):
        self.failures = {"bucket-create"}
        with redirect_stderr(io.StringIO()) as diagnostics, self.assertRaisesRegex(InitError, "unused target name"):
            self.manual()
        self.assertEqual(self.operations[-1], "bucket-create")
        self.assertIn(MANUAL_DATABASE, diagnostics.getvalue())
        self.assertNotIn(MANUAL_BUCKET, diagnostics.getvalue())

    def test_manual_object_corruption_retains_both_targets_and_skips_remapping(self):
        self.failures = {"wrong-object"}
        with (
            redirect_stderr(io.StringIO()) as diagnostics,
            self.assertRaisesRegex(RestoreError, "MinIO object size, path or hash"),
        ):
            self.manual()
        self.assertEqual(self.operations[-1], "readback")
        self.assertNotIn("remap", self.operations)
        self.assertIn(MANUAL_DATABASE, diagnostics.getvalue())
        self.assertIn(MANUAL_BUCKET, diagnostics.getvalue())

    def test_primary_cli_resumes_only_original_writers_after_app_read_and_remap(self):
        self.configure_primary()
        self.environment = "production"
        cli = ["edugrade_ops.py", "restore-primary", "--backup-directory", str(self.backup), "--compose-file",
               str(self.compose_file), "--env-file", str(self.env_file), "--expected-compose-project", PROJECT,
               "--target-database", self.primary_db, "--target-bucket", self.primary_bucket, "--confirm-restore",
               "--allow-primary-database", "--allow-primary-bucket", "--allow-production-restore"]
        with (
            patch.object(sys, "argv", cli), redirect_stdout(io.StringIO()) as output,
            redirect_stderr(io.StringIO()) as diagnostics,
        ):
            main()
        self.assertEqual(diagnostics.getvalue(), "")
        self.assertEqual(json.loads(output.getvalue())["bucket"], self.primary_bucket)
        self.assertEqual(self.restore_input.read_bytes(), DUMP)
        self.assertEqual(self.remapped, self.primary_bucket)
        self.assertEqual(self.operations, ["image-inspect", "dump-list", "stop", "restore", "references", "ledger", "grant-reset",
                                           "primary-bucket", "mirror", "readback", "remap", "references", "start"])

    def test_primary_cache_reset_error_keeps_original_writers_stopped(self):
        self.failures = {"grant-reset"}
        with redirect_stderr(io.StringIO()), self.assertRaisesRegex(InitError, "authorization cache journal reset failed"):
            self.primary()
        self.assertEqual(self.operations[-2:], ["ledger", "grant-reset"])
        self.assertEqual(self.writers, [])
        self.assertNotIn("start", self.operations)

    def test_primary_restore_checks_stopped_student_gateways_before_stopping_other_writers(self):
        self.student_gateway_running = False
        cases = (
            ({"EDUGRADE_POSTGRES_DSN": self.dsn_template + "previous_db"}, "deployed gateway PostgreSQL target"),
            ({APPLICATION_KEYS[1]: "previous-application-secret"}, "matching MinIO application credentials"),
        )
        for overrides, diagnostic in cases:
            with self.subTest(diagnostic=diagnostic):
                self.deployed_student_overrides = overrides
                with self.assertRaisesRegex(RestoreError, diagnostic):
                    self.primary()
                self.assert_not_dump_validated()
                self.assert_no_mutation()

    def test_primary_restore_keeps_student_gateway_stopped_until_verified(self):
        # 学生域和管理域可用不同挂载路径，但恢复时必须核对同一个应用身份。
        self.student_gateway_running = True
        key = APPLICATION_KEYS[1]
        file_env = {key: "", key + "_FILE": "/run/secrets/student-minio"}
        self.student_gateway_overrides = self.deployed_student_overrides = file_env
        with patch("deployment_restore_primary.read_deployed_file", return_value=APP_SECRET) as read_file:
            self.primary()
        read_file.assert_called_once_with(self.compose, STUDENT_GATEWAY, "/run/secrets/student-minio",
                                          error="Primary restore requires matching MinIO application credentials in the gateway and recovery tools.")
        self.assertIn(("stop", "--time", "60", GATEWAY, WRITER, STUDENT_GATEWAY), self.calls)
        self.assertEqual(self.calls[-1], ("start", GATEWAY, WRITER, STUDENT_GATEWAY))
        self.assertLess(self.operations.index("readback"), self.operations.index("start"))

    def test_manual_restore_does_not_report_success_without_cache_reset_confirmation(self):
        self.failures = {"grant-reset-unconfirmed"}
        with redirect_stderr(io.StringIO()), self.assertRaisesRegex(RestoreError, "authorization cache journal reset failed"):
            self.manual()
        self.assertEqual(self.operations[-2:], ["ledger", "grant-reset"])
        self.assertNotIn("bucket-create", self.operations)
        self.assertNotIn("start", self.operations)

    def test_primary_requires_both_flags_and_exact_deployed_pair(self):
        for flag in ("allow_primary_database", "allow_primary_bucket"):
            with self.subTest(flag=flag), self.assertRaisesRegex(RestoreError, "requires both"):
                self.primary(**{flag: False})
        self.assertEqual(self.calls, [])
        for targets in ({"database": MANUAL_DATABASE}, {"bucket": MANUAL_BUCKET}):
            with self.subTest(targets=targets), self.assertRaisesRegex(RestoreError, "must be restored together"):
                self.primary(**targets)
        self.environment = "staging"
        with self.assertRaisesRegex(RestoreError, "allow-production-restore"):
            self.primary()
        self.assert_not_dump_validated()

    def test_primary_rejects_stale_gateway_credentials_and_deployed_root_identity_before_writers_stop(self):
        for overrides in (self.gateway_overrides, self.deployed_gateway_overrides):
            overrides[APPLICATION_KEYS[0]] = "old-application-key"
            with self.assertRaisesRegex(RestoreError, "matching MinIO application credentials"):
                self.primary()
            overrides.clear()
        self.tool_app_key = "root"
        with self.assertRaisesRegex(RestoreError, "matching MinIO application credentials"):
            self.primary()
        self.tool_app_key = APP_KEY
        self.live_minio_env["MINIO_ROOT_USER"] = APP_KEY
        with self.assertRaisesRegex(RestoreError, "root or unknown"):
            self.primary()
        self.live_minio_env["MINIO_ROOT_USER"] = "root"
        self.live_minio_env["MINIO_ROOT_USER_FILE"] = "root_user"
        self.root_file_result = "present\n" + APP_KEY + "\n"
        with self.assertRaisesRegex(RestoreError, "root or unknown"):
            self.primary()
        self.assert_not_dump_validated()

    def test_primary_accepts_verified_gateway_credentials_from_a_container_file(self):
        key = APPLICATION_KEYS[1]
        gateway_env = {key: "", key + "_FILE": "/run/secrets/minio-app"}
        self.gateway_overrides = self.deployed_gateway_overrides = gateway_env
        self.live_minio_env["MINIO_ROOT_USER_FILE"] = "optional_root"
        with patch("deployment_restore_primary.read_deployed_file", return_value=APP_SECRET) as read_file:
            evidence = self.primary()
        read_file.assert_called_once_with(self.compose, GATEWAY, "/run/secrets/minio-app",
                                          error="Primary restore requires matching MinIO application credentials in the gateway and recovery tools.")
        self.assertEqual(evidence["database"], self.primary_db)
        self.assertIn("root-file", self.operations)

    def test_primary_preflight_or_stop_failure_leaves_no_data_change_and_preserves_first_error(self):
        self.failures = {"dump-list"}
        with self.assertRaisesRegex(RestoreError, "dump validation failed"):
            self.primary()
        self.assertNotIn("stop", self.operations)
        self.failures = {"stop", "start"}
        with (
            redirect_stderr(io.StringIO()) as diagnostics,
            self.assertRaisesRegex(InitError, "Unable to stop all application writers"),
        ):
            self.primary()
        self.assertEqual(self.operations[-2:], ["stop", "start"])
        self.assertIn("Unable to restart the original application containers", diagnostics.getvalue())
        self.assertNotIn(SECRET, diagnostics.getvalue())
        self.assertNotIn("restore", self.operations)

    def test_primary_create_target_database_recreates_only_after_stop_and_fails_closed(self):
        self.primary_db = self.deployed_db = "postgres"
        self.failures = {"createdb"}
        with redirect_stderr(io.StringIO()) as diagnostics, self.assertRaisesRegex(InitError, "Unable to recreate"):
            self.primary(recreate_database=True)
        self.assertEqual(self.operations[-3:], ["stop", "dropdb", "createdb"])
        destructive_commands = [command for command in self.calls if {"dropdb", "createdb"}.intersection(command)]
        for command in destructive_commands:
            self.assertIn("--maintenance-db=template1", command)
        self.assertEqual(self.writers, [])
        self.assertIn("were not restarted", diagnostics.getvalue())

    def test_primary_app_read_remap_or_object_failure_stays_in_maintenance(self):
        for failure in ("readback", "wrong-object", "remap"):
            with self.subTest(failure=failure):
                self.operations.clear()
                self.failures = {failure}
                with redirect_stderr(io.StringIO()) as diagnostics, self.assertRaises(RestoreError if failure != "readback" else InitError):
                    self.primary()
                self.assertNotIn("start", self.operations)
                self.assertEqual(self.writers, [])
                self.assertIn(GATEWAY, diagnostics.getvalue())
                self.assertNotIn(APP_SECRET, diagnostics.getvalue())

    def test_primary_detects_writer_reappearance_before_bucket_remapping(self):
        self.writer_reappears_after = "readback"
        with (
            redirect_stderr(io.StringIO()) as diagnostics,
            self.assertRaisesRegex(ValueError, "Application writers are running"),
        ):
            self.primary()
        self.assertNotIn("remap", self.operations)
        self.assertNotIn("start", self.operations)
        self.assertIn("did not complete verification", diagnostics.getvalue())

    def test_primary_restart_failure_withholds_success_evidence(self):
        self.failures = {"start"}
        with self.assertRaisesRegex(InitError, "Unable to restart the original application containers"):
            self.primary()
        self.assertEqual(self.operations[-3:], ["remap", "references", "start"])

    def test_primary_resumes_original_writers_if_dump_cannot_open_after_stop(self):
        self.remove_archive_on_stop = True
        with self.assertRaisesRegex(RestoreError, "PostgreSQL primary restore failed"):
            self.primary()
        self.assertEqual(self.operations[-2:], ["stop", "start"])
        self.assertEqual(self.writers, [GATEWAY, WRITER])

    def test_primary_preserves_app_error_when_local_readback_cleanup_fails(self):
        self.failures = {"readback"}
        with (
            patch("deployment_restore_primary.tempfile.TemporaryDirectory.cleanup", side_effect=OSError),
            redirect_stderr(io.StringIO()) as diagnostics,
            self.assertRaisesRegex(InitError, "identity could not verify"),
        ):
            self.primary()
        self.assertIn("Unable to remove temporary primary restore verification files", diagnostics.getvalue())
        self.assertNotIn("start", self.operations)

    def test_remap_sql_matches_the_primary_restore_transaction(self):
        # 真实 PostgreSQL 夹具验证了原事务。共用演练保留同样的触发器与回滚语义。
        ps_source = Path(__file__).with_name("recovery-common.ps1").read_text(encoding="utf-8-sig")
        remap_function = ps_source[ps_source.index("function Get-RecoveryBucketRemapSQL"):]
        original = re.search(r"(?ms)^BEGIN;\n.*?^COMMIT;$", remap_function).group()
        for old, new in ((chr(96) + "$remap" + chr(96) + "$", "$remap$"), ("$SourceBucket", "@SOURCE_BUCKET@"),
                         ("$TargetBucket", "@TARGET_BUCKET@"), ("$referencesBase64", "@VERIFIED_REFERENCES@")):
            original = original.replace(old, new)
        self.assertEqual(REMAP_TEMPLATE.read_text(encoding="utf-8").strip(), original)


if __name__ == "__main__":
    unittest.main()

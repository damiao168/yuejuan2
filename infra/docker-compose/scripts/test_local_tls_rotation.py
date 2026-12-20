import importlib.util
import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("rotation", Path(__file__).with_name("rotate-local-tls.py"))
rotation = importlib.util.module_from_spec(spec)
spec.loader.exec_module(rotation)


class RotationTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.root = Path(self.temporary.name)
        self.env = self.root / ".env"
        self.original = b"EDUGRADE_ENV=local\nEDUGRADE_INTERNAL_CA_DIR=./old-ca\nEDUGRADE_GRADING_AGENT_TLS_CERTS_DIR=./old-agent\nEDUGRADE_MATH_VERIFY_TLS_CERTS_DIR=./old-math\nUNCHANGED=secret-fixture\n"
        self.env.write_bytes(self.original)
        self.calls = []
        self.compose_files_used = []
        self.issued_days = []
        self.failures = 0
        self.running = "api-gateway\ngrading-agent\nnginx\n"
        self.deployed_overlays = ()
        self.project = "local-fixture"
        self.deployed_hash = "a" * 64
        self.container_serial = 0
        self.compose_environment = "local"
        self.document_endpoint_override = None
        self.grading_certificate_override = None
        self.validator = lambda path: None
        self.environment = patch.dict("os.environ", {}, clear=True)
        self.environment.start()
    def tearDown(self):
        self.environment.stop()
        self.temporary.cleanup()
    def generator(self, root, executable, days):
        self.issued_days.append(days)
        root.mkdir(parents=True)
        (root / "kept-private-key").write_text("fixture")
    def runner(self, directory, command):
        self.assertEqual(directory, self.root)
        if command[0] == "inspect":
            files = ",".join(str(path) for path in (self.root / "docker-compose.yml", *self.deployed_overlays))
            return "\n".join(json.dumps([service, self.project, str(self.root), files, self.deployed_hash, "False", True])
                             for service in self.running.split())
        env_file = Path(command[command.index("--env-file") + 1])
        profile = command.index("--profile")
        self.assertEqual(command[profile + 1], "*")
        arguments = command[profile + 2:]
        files = tuple(Path(command[index + 1]) for index, token in enumerate(command[:profile]) if token == "-f")
        self.calls.append(arguments)
        self.compose_files_used.append(files)
        if arguments[0] == "ps":
            return "\n".join(f"{index:064x}" for index, _ in enumerate(self.running.split(), 1 + self.container_serial))
        if arguments[:2] == ["config", "--format"]:
            project = command[command.index("--project-name") + 1] if "--project-name" in command else self.project
            return json.dumps({"name": project, "services": self.render_services(env_file),
                               "env_hash": rotation.digest(env_file.read_bytes()),
                               "overlay_hashes": [rotation.digest(path.read_bytes()) for path in files[1:]]})
        if arguments[:2] == ["config", "--hash"]:
            value = "b" if b"rotations" in env_file.read_bytes() else "a"
            return "\n".join(f"{service} {value * 64}" for service in arguments[2].split(","))
        if arguments[0] == "up" and self.failures:
            self.failures -= 1
            raise RuntimeError("health fixture failed")
        return ""

    def render_services(self, env_file):
        settings = dict(line.split("=", 1) for line in env_file.read_text().splitlines())
        document_endpoint = self.document_endpoint_override or settings.get("EDUGRADE_DOCUMENT_AI_SERVICE_URL", "")
        ca = self.root / settings["EDUGRADE_INTERNAL_CA_DIR"]
        grading_certs = self.grading_certificate_override or settings["EDUGRADE_GRADING_AGENT_TLS_CERTS_DIR"]
        document_certs = settings.get("EDUGRADE_DOCUMENT_AI_TLS_CERTS_DIR", "./old-document")

        def bind(source, target):
            return {"source": str(source), "target": target, "type": "bind", "read_only": True}

        services = {service: {"environment": {"EDUGRADE_ENV": self.compose_environment},
                              "volumes": [bind(ca, "/run/secrets/internal-ca")]}
                    for service in rotation.REQUIRED_SERVICES | set(self.running.split())}
        for service in ("api-gateway", "student-api-gateway", "edugrade-worker"):
            if service in services:
                services[service]["environment"]["EDUGRADE_DOCUMENT_AI_SERVICE_URL"] = document_endpoint
        services["grading-agent"]["volumes"].append(bind(self.root / grading_certs, "/run/secrets/grading-agent-tls"))
        if "document-ai-service" in services:
            services["document-ai-service"]["volumes"].append(bind(self.root / document_certs, "/run/secrets/document-ai-tls"))
        if "prometheus" in services:
            services["prometheus"]["volumes"] = [bind(ca / "ca.crt", "/run/secrets/internal-ca/ca.crt")]
        return services

    def rotate(self, recover=False, days=None, overlays=(), project=None):
        return rotation.rotate(self.env, self.root, Path("unused"), days=days, recover=recover, runner=self.runner,
                               generator=self.generator, validator=self.validator, overlays=overlays, project=project)

    def overlay_files(self):
        overlays = (self.root / "compose.grading-secrets.yml", self.root / "compose.grading-receipts.yml")
        for path in overlays:
            path.write_text("fixture model", encoding="utf-8")
        self.deployed_overlays = overlays
        return overlays
    def test_healthy_switch_changes_only_tls_directories_and_preserves_keys(self):
        self.assertIn("services healthy", self.rotate())
        self.assertEqual(self.issued_days, [2])
        self.assertIn(b"UNCHANGED=secret-fixture", self.env.read_bytes())
        self.assertNotIn(b"./old-ca", self.env.read_bytes())
        self.assertTrue(list((self.root / "certs/rotations").glob("*/kept-private-key")))
        self.assertFalse(self.env.with_name(".env.tls-rotation.json").exists())
        self.assertIn("--wait", self.calls[-1])
        self.assertIn("--no-build", self.calls[-1])
        self.assertEqual(self.calls[-1][self.calls[-1].index("--pull") + 1], "never")
        self.assertNotIn("prometheus", self.calls[-1])
    def test_split_service_rolls_back_its_own_certificate_directory(self):
        self.env.write_bytes(self.original + b"EDUGRADE_DOCUMENT_AI_SERVICE_URL=https://document-ai-service:8100\n"
                             b"EDUGRADE_DOCUMENT_AI_TLS_CERTS_DIR=./old-document\n")
        self.running += "document-ai-service\n"
        self.failures = 1
        with self.assertRaisesRegex(RuntimeError, "previous configuration and services restored"):
            self.rotate()
        self.assertIn(b"EDUGRADE_DOCUMENT_AI_TLS_CERTS_DIR=./old-document", self.env.read_bytes())
        self.assertIn("document-ai-service", self.calls[-1])

    def test_running_prometheus_switches_ca_and_is_included_in_recovery(self):
        self.running += "prometheus\ngrafana\n"
        self.failures = 2
        with self.assertRaisesRegex(RuntimeError, "recovery failed"):
            self.rotate()
        self.assertIn("restored and services healthy", self.rotate(recover=True))
        restarts = [call for call in self.calls if call[0] == "up"]
        self.assertEqual(len(restarts), 3)
        for call in restarts:
            self.assertIn("prometheus", call)
            self.assertNotIn("grafana", call)
    def test_explicit_local_validity_is_forwarded(self):
        self.assertIn("services healthy", self.rotate(days=365))
        self.assertEqual(self.issued_days, [365])
    def test_failed_health_restores_configuration_and_restarts_old_services(self):
        self.failures = 1
        with self.assertRaisesRegex(RuntimeError, "previous configuration and services restored"):
            self.rotate()
        self.assertEqual(self.env.read_bytes(), self.original)
        self.assertEqual(sum(call[0] == "up" for call in self.calls), 2)
    def test_preflight_failure_never_switches_or_restarts(self):
        def reject(path):
            raise ValueError("invalid fixture certificate")
        self.validator = reject
        with self.assertRaisesRegex(ValueError, "invalid fixture"):
            self.rotate()
        self.assertEqual(self.env.read_bytes(), self.original)
        self.assertFalse(any(call[0] == "up" for call in self.calls))
    def test_concurrent_configuration_edit_is_not_overwritten(self):
        self.validator = lambda path: self.env.write_bytes(self.original + b"OTHER=changed\n")
        with self.assertRaisesRegex(ValueError, "changed during preparation"):
            self.rotate()
        self.assertTrue(self.env.read_bytes().endswith(b"OTHER=changed\n"))
    def test_failed_rollback_keeps_journal_and_can_resume(self):
        self.failures = 2
        with self.assertRaisesRegex(RuntimeError, "recovery failed"):
            self.rotate()
        journal = self.env.with_name(".env.tls-rotation.json")
        self.assertTrue(journal.exists())
        self.assertNotIn("secret-fixture", journal.read_text())
        self.assertIn("restored and services healthy", self.rotate(recover=True))
        self.assertFalse(journal.exists())
    def test_production_and_process_directory_override_are_rejected(self):
        self.env.write_text("EDUGRADE_ENV=production\n")
        with self.assertRaisesRegex(ValueError, "limited to local"):
            self.rotate()
        with patch.dict("os.environ", {rotation.KEYS[0]: "override"}), self.assertRaisesRegex(ValueError, "overrides"):
            self.rotate()
    def test_custom_api_https_is_not_left_trusting_an_old_ca(self):
        self.env.write_bytes(self.original + b"EDUGRADE_INTERNAL_TLS_PORT=8443\n")
        with self.assertRaisesRegex(ValueError, "coordinated PKI"):
            self.rotate()
        self.assertFalse(self.calls)

    def test_missing_or_reordered_overlays_stop_before_generation(self):
        overlays = self.overlay_files()
        for files in ((), tuple(reversed(overlays))):
            with self.subTest(files=files), self.assertRaisesRegex(ValueError, "ordered --compose-overlay"):
                self.rotate(overlays=files)
        self.assertEqual(self.env.read_bytes(), self.original)
        self.assertFalse(self.issued_days)
        self.assertFalse(any(call[0] == "up" for call in self.calls))

    def test_switch_and_rollback_keep_ordered_overlays_and_running_replicas(self):
        overlays = self.overlay_files()
        self.running += "student-api-gateway\ngrading-agent\n"
        self.failures = 1
        with self.assertRaisesRegex(RuntimeError, "previous configuration and services restored"):
            self.rotate(overlays=overlays, project=self.project)
        self.assertEqual(self.env.read_bytes(), self.original)
        self.assertTrue(all(files == (self.root / "docker-compose.yml", *overlays) for files in self.compose_files_used))
        restarts = [call for call in self.calls if call[0] == "up"]
        self.assertEqual(len(restarts), 2)
        for call in restarts:
            self.assertIn("grading-agent=2", call)
            self.assertIn("student-api-gateway", call)

    def test_recovery_refuses_wrong_stack_and_changed_overlay_contents(self):
        overlays = self.overlay_files()
        self.failures = 2
        with self.assertRaisesRegex(RuntimeError, "recovery failed"):
            self.rotate(overlays=overlays)
        journal = self.env.with_name(".env.tls-rotation.json")
        saved = journal.read_bytes()
        with self.assertRaisesRegex(ValueError, "original Compose project and ordered --compose-overlay"):
            self.rotate(recover=True)
        with self.assertRaisesRegex(ValueError, "original Compose project and ordered --compose-overlay"):
            self.rotate(recover=True, overlays=overlays, project="another-local-stack")
        overlays[0].write_text("updated settings", encoding="utf-8")
        with self.assertRaisesRegex(ValueError, "Compose configuration changed since rotation"):
            self.rotate(recover=True, overlays=overlays)
        self.assertEqual(journal.read_bytes(), saved)
        self.assertEqual(self.env.read_bytes(), self.original)
        self.assertEqual(sum(call[0] == "up" for call in self.calls), 2)
        overlays[0].write_text("fixture model", encoding="utf-8")
        self.assertIn("restored and services healthy", self.rotate(recover=True, overlays=overlays))
        self.assertFalse(journal.exists())

    def test_running_config_hash_mismatch_is_rejected_before_generation(self):
        self.deployed_hash = "c" * 64
        with self.assertRaisesRegex(ValueError, "configuration differs from Compose inputs"):
            self.rotate()
        self.assertFalse(self.issued_days)
        self.assertEqual(self.env.read_bytes(), self.original)

    def test_overlay_cannot_select_a_production_runtime(self):
        self.compose_environment = "production"
        with self.assertRaisesRegex(ValueError, "limited to local"):
            self.rotate()
        self.assertFalse(self.issued_days)
        self.assertEqual(self.env.read_bytes(), self.original)

    def test_overlay_cannot_keep_mounting_the_old_certificate_directory(self):
        overlays = self.overlay_files()
        self.grading_certificate_override = "./old-agent"
        with self.assertRaisesRegex(ValueError, "TLS mount for grading-agent .*does not use the prepared directory"):
            self.rotate(overlays=overlays)
        self.assertEqual(self.env.read_bytes(), self.original)
        self.assertFalse(any(call[0] == "up" for call in self.calls))

    def test_overlay_cannot_redirect_document_requests_outside_the_local_configuration(self):
        overlays = self.overlay_files()
        self.document_endpoint_override = "https://external.invalid"
        with self.assertRaisesRegex(ValueError, "Compose document service endpoints must match"):
            self.rotate(overlays=overlays)
        self.assertFalse(self.issued_days)
        self.assertEqual(self.env.read_bytes(), self.original)

    def test_same_configuration_container_replacement_stops_before_switch(self):
        def replace_containers(path):
            # 准备过程中由另一条启动命令重建，配置摘要和副本数仍相同。
            self.container_serial += 100

        self.validator = replace_containers
        with self.assertRaisesRegex(ValueError, "Running consumers changed during preparation"):
            self.rotate()
        self.assertEqual(self.env.read_bytes(), self.original)
        self.assertFalse(any(call[0] == "up" for call in self.calls))


if __name__ == "__main__":
    unittest.main()

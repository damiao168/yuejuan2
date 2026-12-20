import sys
import unittest
from argparse import Namespace
from pathlib import Path
from unittest.mock import Mock, patch

with patch.object(sys, "path", [str(Path(__file__).resolve().parents[2] / "cli"), *sys.path]):
    import start_local_ocr_fast as fast


class FastOcrTest(unittest.TestCase):
    def setUp(self):
        self.compose_file = Path("/fixture/compose.yml")
        self.env_file = Path("/fixture/deployment.env")
        self.overlays = (Path("/fixture/ocr-secrets.yml"), Path("/fixture/document.yml"))
        self.args = Namespace(openssl="", build=False)
        self.tls = {"prepare_tls": Mock(), "openssl_executable": Mock(return_value="fixture-openssl")}
        self.calls = Mock()
        self.compose = self.calls.compose
        self.compose.container_ids.side_effect = lambda service, *_args: [] if service == "ocr-worker" else ["existing"]
        self.settings = {"EDUGRADE_ENV": "local", "EDUGRADE_API_PORT": "18080"}
        self.api = {"EDUGRADE_ENV": "local", "EDUGRADE_AI_SERVICE_URL": "https://grading-agent:8100"}
        self.worker = {}
        self.services = {
            "api-gateway": {"environment": self.api},
            "edugrade-worker": {"environment": self.worker},
            "ocr-worker": {"depends_on": {"math-verification-worker": {"condition": "service_healthy"}}},
        }
        self.compose.configuration.return_value = ("fixture", self.services)
        self.accounts = {"ocr": {"EDUGRADE_OCR_WORKER_USERNAME": "ocr_worker"}}
        patches = (
            patch.object(fast.preflight, "load_settings", return_value=self.settings),
            patch.object(fast.preflight, "check_settings", return_value=("local", False)),
            patch.object(fast.preflight, "check_docker"),
            patch.object(fast, "effective_secret_settings", side_effect=lambda values, *_args: values),
            patch.object(fast.deployment, "Compose", return_value=self.compose),
            patch.object(fast.deployment, "worker_configuration", return_value=(self.accounts, set())),
            patch.object(fast.deployment, "verify_worker_logins", self.calls.verify_worker_logins),
        )
        for override in patches:
            override.start()
            self.addCleanup(override.stop)

    def start(self):
        fast.start_ocr(self.args, self.tls, self.compose_file, self.env_file, self.overlays)

    def test_split_stack_reuses_overlays_and_only_adds_ocr_after_role_check(self):
        document = "https://document-ai-service:8100"
        self.settings["EDUGRADE_DOCUMENT_AI_SERVICE_URL"] = self.api["EDUGRADE_DOCUMENT_AI_SERVICE_URL"] = document
        self.worker["EDUGRADE_DOCUMENT_AI_SERVICE_URL"] = document
        self.args.build = True

        self.start()

        self.tls["prepare_tls"].assert_called_once_with(self.env_file, self.compose_file.parent, "fixture-openssl")
        fast.deployment.Compose.assert_called_once_with(self.compose_file, self.env_file, self.overlays)
        fast.deployment.worker_configuration.assert_called_once_with(self.compose, self.services, ("ocr-worker",))
        commands = [call.args for call in self.compose.run.call_args_list]
        self.assertEqual(commands[0], ("--profile", "ocr", "build", "ocr-worker"))
        self.assertEqual(commands[1][-6:], ("postgres", "redis", "minio", "math-verification-worker", "grading-agent", "document-ai-service"))
        self.assertEqual(commands[2][-1], "edugrade-worker")
        self.assertEqual(commands[3][-1], "api-gateway")
        self.assertEqual(commands[4][-1], "ocr-worker")
        for command in commands[1:4]:
            self.assertEqual(command[2], "start")
            self.assertIn("--wait", command)
        self.assertIn("--no-deps", commands[4])
        self.compose.container_ids.assert_any_call("grading-agent", "--all")
        self.calls.verify_worker_logins.assert_called_once_with("http://127.0.0.1:18080", self.accounts)
        relevant = [call[0] for call in self.calls.mock_calls if call[0] in ("compose.run", "verify_worker_logins")]
        self.assertEqual(relevant[-2:], ["verify_worker_logins", "compose.run"])

    def test_failed_role_check_starts_neither_ocr_nor_extra_workers(self):
        self.calls.verify_worker_logins.side_effect = fast.deployment.InitError("wrong worker role")
        with self.assertRaisesRegex(fast.deployment.InitError, "wrong worker role"):
            self.start()
        commands = [call.args for call in self.compose.run.call_args_list]
        self.assertEqual([command[-1] for command in commands], ["grading-agent", "edugrade-worker", "api-gateway"])

    def test_rejects_split_endpoint_drift_before_starting_containers(self):
        self.api["EDUGRADE_DOCUMENT_AI_SERVICE_URL"] = "https://document-ai-service:8100"
        with self.assertRaisesRegex(fast.deployment.InitError, "Document service settings differ"):
            self.start()
        self.compose.run.assert_not_called()

    def test_missing_control_service_requires_init_before_building_or_starting(self):
        self.args.build = True
        self.compose.container_ids.side_effect = lambda service, *_args: [] if service == "grading-agent" else ["existing"]
        with self.assertRaisesRegex(fast.deployment.InitError, "must be created by full init: grading-agent"):
            self.start()
        self.compose.run.assert_not_called()
        self.calls.verify_worker_logins.assert_not_called()


if __name__ == "__main__":
    unittest.main()

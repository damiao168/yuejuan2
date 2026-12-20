"""用 Docker 命令桩验证首次部署和升级的状态边界。"""

import io
import json
import os
import shutil
import subprocess
import sys
import tempfile
import threading
import unittest
from contextlib import redirect_stderr, redirect_stdout
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest.mock import patch

COMPOSE_ROOT = Path(__file__).resolve().parents[1]
with patch.object(sys, "path", [str(COMPOSE_ROOT.parent / "cli"), *sys.path]):
    import deployment_init as init
    import edugrade_ops as ops

SECRET = "synthetic-fixture-Pa$$word'双"
TOKEN = "synthetic-fixture-access-token"
RETIRED = "a" * 64
GO_REPLICAS = ("b" * 64, "c" * 64)
ONE_OFF = "d" * 64
GATEWAY_ONE_OFF = "1" * 64
STUDENT_GATEWAY_REPLICAS = ("2" * 64, "3" * 64)
OCR_REPLICAS = ("e" * 64, "f" * 64)
CONTAINER = "0" * 64
MODEL_SETTINGS = {
    "EDUGRADE_GRADING_MODEL_BASE_URL": "https://models.example.invalid/v1",
    "EDUGRADE_GRADING_MODEL_NAME": "synthetic-vision",
    "EDUGRADE_AI_MODEL_VERSION": "synthetic-managed-vision",
    "EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY": "synthetic-model-master-key-0000000000000000",
    "EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY": "synthetic-review-evidence-key-1111111111111111",
    "EDUGRADE_GRADING_MODEL_API_KEY": "synthetic-grading-model-api-key-2222222222222222",
}


class ServiceLogin(BaseHTTPRequestHandler):
    def log_message(self, _format, *_arguments):
        pass

    def do_POST(self):
        payload = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.server.received.append((self.path, payload, self.headers.get("Authorization")))
        if self.path.endswith("/token"):
            role = init.WORKER_ACCOUNTS[payload["username"]][1]
            data = json.dumps({"access_token": TOKEN,
                               "user": {"roles": [role, "unexpected"] if self.server.bad_role else [role]}}).encode()
            self.send_response(200)
            self.end_headers()
            self.wfile.write(data)
        else:
            self.send_response(204)
            self.end_headers()


class PortableInitTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="edugrade init ")
        self.addCleanup(temporary.cleanup)
        self.directory = Path(temporary.name)
        self.env_file = self.directory / "deployment.env"
        self.compose_file = self.directory / "deployment.yml"
        self.compose_file.write_text("services: {}\n", encoding="utf-8")
        self.calls = []
        self.secrets = {}
        self.provision_input = None
        self.failure = None
        self.schema_output = "000252\n"
        self.running = ["api-gateway", "ocr-worker"]
        self.retired = RETIRED + "\n"
        self.student_gateway_after_stop = ""
        self.unhealthy = ""
        self.services = {
            "db-migrate": {"image": "fixture-migrate:local"},
            "api-gateway": {"image": "fixture-api:local", "environment": {"EDUGRADE_ENV": "production"}},
            "edugrade-worker": {"image": "fixture-worker:local", "environment": {"EDUGRADE_AI_GRADING_ENABLED": "true"}},
            "student-api-gateway": {"image": "fixture-api:local"},
            "student-portal": {"image": "fixture-student:local"},
            "student-edge": {"image": "fixture-edge:local"},
        }
        for profile, (prefix, _) in init.WORKER_ACCOUNTS.items():
            for worker in init.WORKER_PROFILES[profile]:
                self.services[worker] = {"environment": {f"{prefix}_TENANT_CODE": "platform",
                                                         f"{prefix}_USERNAME": profile, f"{prefix}_PASSWORD": SECRET}}
        self.tls = {"add_cli_arguments": lambda _parser: None,
                    "prepare_tls": lambda *args: self.calls.append((("tls",), {})),
                    "openssl_executable": lambda _value: "fixture-openssl"}
        self.settings()

    def settings(self, **updates):
        fixture = (COMPOSE_ROOT / ".env.example").read_text(encoding="utf-8-sig")
        values = {**MODEL_SETTINGS, **updates}
        self.env_file.write_text(fixture + "\n" + "".join(f"{key}={value}\n" for key, value in values.items()),
                                 encoding="utf-8-sig")

    def docker(self, arguments, **options):
        self.assertEqual(arguments[0], "docker")
        self.assertEqual(options["stderr"], subprocess.DEVNULL)
        self.assertNotIn(SECRET, " ".join(arguments))
        command = tuple(arguments[1:])
        if "provision-local-workers" in command:
            self.provision_input = options.get("input")
        self.calls.append((command, options.get("env") or {}))
        output = ""
        if self.failure and self.failure(command):
            return subprocess.CompletedProcess(arguments, 1, SECRET, SECRET)
        if ("config", "--format", "json") == command[-3:]:
            output = json.dumps({"name": "upgrade-fixture", "services": self.services, "secrets": self.secrets})
        elif command[-4:] == ("ps", "--services", "--status", "running"):
            output = "\n".join(self.running)
        elif command[:1] == ("compose",) and "-q" in command:
            ids = {
                "ocr-worker": OCR_REPLICAS,
                "edugrade-worker": (*GO_REPLICAS, ONE_OFF),
                "api-gateway": (CONTAINER, GATEWAY_ONE_OFF),
                "student-api-gateway": STUDENT_GATEWAY_REPLICAS,
            }
            output = "\n".join(ids.get(command[-1], (CONTAINER,)))
        elif command[:1] == ("inspect",) and command[2] == init.ONEOFF_FORMAT:
            output = "\n".join(f"{container_id}|{container_id in (ONE_OFF, GATEWAY_ONE_OFF)}" for container_id in command[3:])
        elif command[:1] == ("inspect",) and command[2] == init.READINESS_FORMAT:
            if command[-1] in (ONE_OFF, GATEWAY_ONE_OFF):
                output = "exited|"
            else:
                output = "running|unhealthy" if command[-1] == self.unhealthy else "running|healthy"
        elif command[-1:] == ("--schema-version",):
            output = self.schema_output
        elif command[:2] == ("ps", "--quiet"):
            if "label=com.docker.compose.service=student-api-gateway" in command:
                output = self.student_gateway_after_stop
            else:
                output = self.retired
        return subprocess.CompletedProcess(arguments, 0, output, SECRET)

    def execute(self, *arguments, environment=None, skip_smoke=True):
        self.calls.clear()
        self.stdout, self.stderr = io.StringIO(), io.StringIO()
        argv = ["edugrade_ops.py", "init", "--compose-file", self.compose_file.name, "--env-file", self.env_file.name]
        if skip_smoke:
            argv.append("--skip-smoke")
        argv.extend(arguments)
        # 文件路径和 Docker 的工作目录都带空格，Docker 命令始终使用独立参数传递。
        current = Path.cwd()
        self.assertNotEqual(current, self.directory)
        try:
            os.chdir(self.directory)
            with (
                patch.dict(os.environ, environment or {}, clear=True),
                patch.object(ops.runpy, "run_path", return_value=self.tls),
                patch.object(init.subprocess, "run", side_effect=self.docker),
                patch.object(sys, "argv", argv),
                redirect_stdout(self.stdout),
                redirect_stderr(self.stderr),
            ):
                try:
                    ops.main()
                    result = 0
                except SystemExit as error:
                    result = error.code
                self.assertEqual(os.environ.copy(), environment or {})
        finally:
            os.chdir(current)
        self.assertNotIn(SECRET, self.stdout.getvalue() + self.stderr.getvalue())
        self.assertNotIn(TOKEN, self.stdout.getvalue() + self.stderr.getvalue())
        return result

    def commands(self):
        return [command for command, _ in self.calls]

    def call(self, word):
        return next(command for command in self.commands() if word in command)

    def test_split_documents_start_with_their_own_health_check(self):
        self.settings(COMPOSE_PROFILES="document-ai", EDUGRADE_DOCUMENT_AI_SERVICE_URL="https://document-ai-service:8100")
        self.assertEqual(self.execute(), 0, self.stderr.getvalue())
        self.assertIn("document-ai-service", self.call("stop"))
        start = next(command for command in self.commands() if command[-len(init.CORE_SERVICES):] == init.CORE_SERVICES)
        self.assertIn("document-ai-service", start)
        self.assertTrue(any("ps" in command and "document-ai-service" in command for command in self.commands()))

    def test_student_profile_checks_images_and_resumes_gateway_replicas_after_migration(self):
        self.settings(COMPOSE_PROFILES="student-portal")
        self.services["student-api-gateway"]["image"] = "fixture-student-api:local"
        self.assertEqual(self.execute(), 0, self.stderr.getvalue())

        commands = self.commands()
        builds = self.call("build")
        portal_image = ("image", "inspect", "--", "fixture-student:local")
        gateway_image = ("run", "--rm", "--pull=never", "--network", "none", "--entrypoint", "api-gateway",
                         "fixture-student-api:local", "--check-schema-version", "000252")
        stop = self.call("stop")
        migration = next(command for command in commands if command[-1:] == ("db-migrate",) and "run" in command)
        start = next(command for command in commands if "up" in command and "student-edge" in command)
        for before, after in zip((builds, gateway_image, portal_image, stop, migration), (gateway_image, portal_image, stop, migration, start)):
            self.assertLess(commands.index(before), commands.index(after))
        self.assertIn("student-portal", builds)
        self.assertTrue(set(init.STUDENT_SERVICES).issubset(stop))
        self.assertTrue(set(init.STUDENT_SERVICES).issubset(start))
        self.assertIn("student-api-gateway=2", start)
        for container in STUDENT_GATEWAY_REPLICAS:
            self.assertIn(("inspect", "--format", init.READINESS_FORMAT, container), commands)
        for service in ("student-portal", "student-edge"):
            self.assertTrue(any("ps" in command and command[-1] == service and "--all" in command for command in commands))

    def test_disabled_student_profile_stops_existing_gateway_and_leaves_it_stopped(self):
        self.settings(COMPOSE_PROFILES="student-portal")
        self.running.extend(init.STUDENT_SERVICES)
        self.assertEqual(self.execute("--skip-build", environment={"COMPOSE_PROFILES": ""}), 0, self.stderr.getvalue())
        self.assertTrue(set(init.STUDENT_SERVICES).issubset(self.call("stop")))
        self.assertFalse(any("up" in command and set(init.STUDENT_SERVICES).intersection(command) for command in self.commands()))

    def test_student_profile_failure_does_not_resume_writers(self):
        self.settings(COMPOSE_PROFILES="student-portal")
        self.running.extend(init.STUDENT_SERVICES)
        self.failure = lambda command: command == ("image", "inspect", "--", "fixture-student:local")
        self.assertEqual(self.execute("--skip-build"), 1)
        self.assertIn("The student-portal image is not available", self.stderr.getvalue())
        self.assertFalse(any("stop" in command for command in self.commands()))

        self.failure = lambda command: command[-1:] == ("db-migrate",) and "run" in command
        self.assertEqual(self.execute("--skip-build"), 1)
        self.assertTrue(set(init.STUDENT_SERVICES).issubset(self.call("stop")))
        self.assertFalse(any("up" in command and "api-gateway" in command for command in self.commands()))

    def test_running_student_gateway_omitted_by_override_blocks_migration(self):
        self.running.append("student-api-gateway")
        del self.services["student-api-gateway"]
        self.assertEqual(self.execute("--skip-build"), 1)
        self.assertIn("missing running student services", self.stderr.getvalue())
        self.assertFalse(any("stop" in command or "up" in command for command in self.commands()))

    def test_student_gateway_remaining_after_stop_blocks_migration(self):
        # Compose 报告 stop 成功时，仍可能有学生域的一次性容器或漏停副本。
        self.student_gateway_after_stop = STUDENT_GATEWAY_REPLICAS[0] + "\n"
        self.assertEqual(self.execute("--skip-build"), 1)
        self.assertIn("student-api-gateway containers are still running", self.stderr.getvalue())
        self.assertIn("student-api-gateway", self.call("stop"))
        self.assertFalse(any("run" in command and command[-1] == "db-migrate" for command in self.commands()))

    def test_migration_order_and_replica_recovery(self):
        self.assertEqual(self.execute("--migration-baseline-version", "000020"), 0, self.stderr.getvalue())
        commands = self.commands()
        probes = [command for command in commands if command[:1] == ("run",)]
        self.assertEqual([command[6] for command in probes],
                         ["db-migrate", "api-gateway", "edugrade-worker", "edugrade-worker"])
        for probe in probes:
            self.assertEqual(probe[:6], ("run", "--rm", "--pull=never", "--network", "none", "--entrypoint"))
        stop = self.call("stop")
        migration = next(command for command in commands if command[-1:] == ("db-migrate",) and "run" in command)
        core = next(command for command in commands if command[-len(init.CORE_SERVICES):] == init.CORE_SERVICES)
        self.assertLess(commands.index(self.call("build")), commands.index(probes[0]))
        self.assertLess(commands.index(probes[-1]), commands.index(stop))
        self.assertLess(commands.index(stop), commands.index(("stop", RETIRED)))
        self.assertLess(commands.index(("stop", RETIRED)), commands.index(migration))
        self.assertLess(commands.index(migration), commands.index(core))
        self.assertIn("EDUGRADE_MIGRATION_BASELINE_VERSION=000020", migration)
        self.assertIn("--pull", migration)
        self.assertEqual(stop[-len(init.OPTIONAL_WORKERS):], init.OPTIONAL_WORKERS)
        self.assertIn("edugrade-worker=2", core)
        workers = next(command for command in commands if command[-1:] == ("edugrade-worker",) and "--scale" in command)
        self.assertIn("ocr-worker=2", workers)
        self.assertIn("edugrade-worker=2", workers)
        self.assertIn("math-verification-worker", workers)
        self.assertNotIn(("inspect", "--format", init.READINESS_FORMAT, ONE_OFF), commands)
        self.assertNotIn(("inspect", "--format", init.READINESS_FORMAT, GATEWAY_ONE_OFF), commands)
        self.assertIn(("ps", "--quiet", "--no-trunc", "--filter", "label=com.docker.compose.project=upgrade-fixture",
                       "--filter", "label=com.docker.compose.service=subjective-grading-worker"), commands)

    def test_invalid_cached_images_never_stop_writers(self):
        for operation in ("--schema-version", "--check-schema-version", "--check-subjective-worker-cutover"):
            with self.subTest(operation=operation):
                self.failure = lambda command, operation=operation: operation in command
                self.assertEqual(self.execute("--skip-build"), 1)
                self.assertNotIn("stop", {part for command in self.commands() for part in command})
                self.assertNotIn("up", {part for command in self.commands() for part in command})
        self.failure = None
        self.schema_output = "000252\n" + SECRET + "\n"
        self.assertEqual(self.execute("--skip-build"), 1)
        self.assertIn("must report one embedded schema version", self.stderr.getvalue())
        self.assertFalse(any("--check-schema-version" in command for command in self.commands()))

    def test_build_and_shutdown_failures_do_not_migrate(self):
        for stage in ("build", "stop", "--no-trunc"):
            with self.subTest(stage=stage):
                self.failure = lambda command, stage=stage: stage in command
                self.assertEqual(self.execute(), 1)
                self.assertFalse(any(command[-1:] == ("db-migrate",) and "run" in command for command in self.commands()))
                self.assertEqual("shutdown began" in self.stderr.getvalue(), stage != "build")
        self.failure = lambda command: command == ("stop", RETIRED)
        self.assertEqual(self.execute("--skip-build"), 1)
        self.assertIn("Could not stop all retired subjective grader containers", self.stderr.getvalue())
        self.assertFalse(any(command[-1:] == ("db-migrate",) and "run" in command for command in self.commands()))

    def test_migration_failure_keeps_new_launch_blocked(self):
        self.failure = lambda command: command[-1:] == ("db-migrate",) and "run" in command
        self.assertEqual(self.execute("--skip-build"), 1)
        self.assertIn("verified pre-upgrade backup", self.stderr.getvalue())
        self.assertFalse(any("--no-build" in command or "minio-init" in command for command in self.commands()))

    def test_profile_precedence_and_optional_workers(self):
        self.running = []
        self.settings(COMPOSE_PROFILES="ocr,vector-search", EDUGRADE_QDRANT_API_KEY=SECRET * 2)
        self.assertEqual(self.execute("--skip-build", "--enable-observability"), 0)
        self.assertIn(("qdrant",), [command[-1:] for command in self.commands()])
        workers = next(command for command in self.commands() if "up" in command and "ocr-worker" in command)
        self.assertTrue(all(worker in workers for worker in ("math-verification-worker", "math-recognition-worker", "paper-formula-worker")))
        self.assertTrue(any(command[-2:] == ("prometheus", "grafana") for command in self.commands()))
        self.assertEqual(self.execute("--skip-build", "--enable-math-verification", environment={"COMPOSE_PROFILES": ""}), 0)
        self.assertTrue(any(command[-2:] == ("math-verification-worker", "edugrade-worker") for command in self.commands()))
        self.assertFalse(any("up" in command and ("qdrant" in command or "ocr-worker" in command) for command in self.commands()))
        self.assertEqual(self.execute("--disable-answer-sheet-workers"), 1)
        self.assertEqual(self.commands(), [])

    def test_disable_processing_still_stops_all_writers(self):
        self.assertEqual(self.execute("--skip-build", "--disable-answer-sheet-workers"), 0)
        self.assertIn("ocr-worker", self.call("stop"))
        self.assertFalse(any("ocr-worker" in command and "up" in command for command in self.commands()))

    def test_unhealthy_sibling_aborts_readiness(self):
        for service, replicas in (("edugrade-worker", GO_REPLICAS), ("ocr-worker", OCR_REPLICAS)):
            with self.subTest(service=service):
                self.unhealthy = replicas[-1]
                self.assertEqual(self.execute("--skip-build"), 1)
                self.assertIn(f"{service} replica {replicas[-1]} failed readiness", self.stderr.getvalue())
                self.assertIn(("inspect", "--format", init.READINESS_FORMAT, replicas[0]), self.commands())
                self.assertNotIn(("inspect", "--format", init.READINESS_FORMAT, ONE_OFF), self.commands())

    def test_bootstrap_uses_secret_only_for_oneoff_and_checks_before_docker(self):
        self.assertEqual(self.execute("--bootstrap-admin"), 1)
        self.assertEqual(self.commands(), [])
        self.assertEqual(self.execute("--skip-build", "--bootstrap-admin",
                                      environment={"EDUGRADE_BOOTSTRAP_PASSWORD": SECRET}), 0)
        scoped = [command for command, environment in self.calls if environment.get("EDUGRADE_BOOTSTRAP_PASSWORD")]
        self.assertEqual(len(scoped), 1)
        self.assertEqual(scoped[0][-4:], ("-e", "EDUGRADE_BOOTSTRAP_PASSWORD", "api-gateway", "bootstrap-admin"))

    def start_login_fixture(self):
        server = ThreadingHTTPServer(("127.0.0.1", 0), ServiceLogin)
        server.received = []
        server.bad_role = False
        thread = threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.01}, daemon=True)
        thread.start()
        self.addCleanup(server.server_close)
        self.addCleanup(thread.join, 5)
        self.addCleanup(server.shutdown)
        self.services["api-gateway"]["environment"]["EDUGRADE_ENV"] = "local"
        self.settings(EDUGRADE_API_PORT=str(server.server_port), EDUGRADE_OCR_WORKER_PASSWORD="raw-value")
        return server

    def test_local_account_provision_and_role_check_before_optional_start(self):
        server = self.start_login_fixture()
        original = {"EDUGRADE_PROVISION_WORKERS": "prior-value"}
        self.assertEqual(self.execute("--skip-build", "--build-workers", "--enable-quality", "--enable-processing",
                                      environment=original), 0, self.stderr.getvalue())
        provision = self.call("provision-local-workers")
        scopes = [environment.get("EDUGRADE_PROVISION_WORKERS") for command, environment in self.calls
                  if command == provision]
        self.assertEqual(scopes, ["ocr,quality,processing"])
        self.assertEqual({payload["username"] for path, payload, _ in server.received if path.endswith("/token")},
                         {"ocr", "quality", "processing"})
        for path, payload, authorization in server.received:
            if path.endswith("/token"):
                self.assertEqual(payload["password"], SECRET)
                self.assertEqual(payload["client_type"], "service")
            else:
                self.assertEqual(authorization, "Bearer " + TOKEN)
        self.assertNotIn("api-gateway", self.call("build"))
        self.assertIn("ocr-worker", self.call("build"))
        for failure in ("provision", "role"):
            with self.subTest(failure=failure):
                self.failure = (lambda command: "provision-local-workers" in command) if failure == "provision" else None
                server.bad_role = failure == "role"
                self.assertEqual(self.execute("--skip-build", environment=original), 1)
                self.assertFalse(any("ocr-worker" in command and "up" in command for command in self.commands()))

    def test_local_worker_login_cannot_use_ambient_http_proxy(self):
        server = self.start_login_fixture()
        # 若走代理，同一个夹具会接收到绝对 URL。登录和注销都必须使用原始路径。
        proxy = f"http://127.0.0.1:{server.server_port}"
        self.assertEqual(self.execute("--skip-build", environment={"HTTP_PROXY": proxy}), 0, self.stderr.getvalue())
        self.assertEqual([path for path, _, _ in server.received], ["/api/v1/auth/token", "/api/v1/auth/logout"])

    def test_local_file_credentials_use_only_one_off_stdin_and_loopback(self):
        server = self.start_login_fixture()
        overlay = self.directory / "fixture worker secrets.yml"
        overlay.write_text("services: {}\n", encoding="utf-8")
        host_file = self.directory / "private worker credential"
        host_file.write_bytes((SECRET + "\r\n").encode("utf-8"))
        self.secrets["ocr-password"] = {"file": str(host_file)}
        for service in init.WORKER_PROFILES["ocr"]:
            self.services[service]["environment"]["EDUGRADE_OCR_WORKER_PASSWORD"] = ""
            self.services[service]["environment"]["EDUGRADE_OCR_WORKER_PASSWORD_FILE"] = "/run/secrets/ocr-password"
            self.services[service]["secrets"] = [{"source": "ocr-password"}]
        args = ("--skip-build", "--compose-overlay", overlay.name)
        self.assertEqual(self.execute(*args), 0, self.stderr.getvalue())
        provision = self.call("provision-local-workers")
        self.assertIn("-T", provision)
        self.assertEqual(provision[-1], "--passwords-stdin")
        self.assertEqual(json.loads(self.provision_input), {"EDUGRADE_OCR_WORKER_PASSWORD": SECRET})
        self.assertTrue(all(SECRET not in environment.values() for _, environment in self.calls))
        for command in self.commands():
            if command[:1] == ("compose",) and command != ("compose", "version"):
                self.assertIn(str(overlay), command)
        self.assertEqual(server.received[0][1]["password"], SECRET)
        host_file.unlink()
        self.assertEqual(self.execute(*args), 1)
        self.assertIn("Cannot read the UTF-8 Compose secret", self.stderr.getvalue())
        self.assertFalse(any("stop" in command or "up" in command for command in self.commands()))

    def test_manual_model_launcher_keeps_global_settings_empty_for_preflight_and_children(self):
        driver = self.directory / "manual_model_fixture.py"
        driver.write_text(
            'import os, subprocess, sys\n'
            'from pathlib import Path\n'
            'sys.path.insert(0, sys.argv[2])\n'
            'from compose_preflight import check_global_model, load_settings\n'
            'from without_global_grading_model import GLOBAL_MODEL_FIELDS\n'
            'assert all(os.environ.get(name) == "" for name in GLOBAL_MODEL_FIELDS)\n'
            'check_global_model(load_settings(Path(sys.argv[1])))\n'
            'check = "import os; assert all(os.environ.get(name) == \'\' for name in " + repr(GLOBAL_MODEL_FIELDS) + ")"\n'
            'subprocess.run([sys.executable, "-B", "-c", check], check=True)\n',
            encoding="utf-8",
        )
        cli = COMPOSE_ROOT.parent / "cli"
        original = self.env_file.read_bytes()
        result = subprocess.run(
            [sys.executable, "-B", str(cli / "without_global_grading_model.py"), str(driver), str(self.env_file), str(cli)],
            env={**os.environ, **MODEL_SETTINGS, "EDUGRADE_AI_ADAPTER_TYPE": "openai_compatible"},
            capture_output=True, check=False,
        )
        self.assertEqual(result.returncode, 0, result.stderr.decode(errors="replace"))
        self.assertEqual(self.env_file.read_bytes(), original)

    def test_platform_wrapper_forwards_bootstrap_and_path_arguments(self):
        scripts = COMPOSE_ROOT / "scripts"
        overlay = self.directory / "fixture worker secrets.yml"
        overlay.write_text("services: {}\n", encoding="utf-8")
        if os.name == "nt":
            commands = [
                [executable, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", str(scripts / "init.ps1"),
                 "-ComposeFile", str(self.compose_file), "-EnvFile", str(self.env_file), "-ComposeOverlay", str(overlay),
                 "-BootstrapAdmin", *mode]
                for executable in filter(None, (shutil.which("powershell.exe"), shutil.which("pwsh.exe")))
                for mode in ((), ("-WithoutGlobalGradingModel",))
            ]
        else:
            commands = [["sh", str(scripts / "init.sh"), "--compose-file", str(self.compose_file),
                         "--env-file", str(self.env_file), "--compose-overlay", str(overlay), "--bootstrap-admin"]]
        self.assertTrue(commands)
        for command in commands:
            with self.subTest(shell=command[0]):
                result = subprocess.run(
                    command, env={**os.environ, "COMPOSE_PROFILES": "", "EDUGRADE_BOOTSTRAP_PASSWORD": ""},
                    text=True, encoding="utf-8", errors="replace", capture_output=True, timeout=30, check=False,
                )
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("Set EDUGRADE_BOOTSTRAP_PASSWORD", result.stdout + result.stderr)

    def test_disabled_grading_still_retires_legacy_worker(self):
        settings = self.services["edugrade-worker"]["environment"]
        settings["EDUGRADE_AI_GRADING_ENABLED"] = "unexpected"
        self.assertEqual(self.execute("--skip-build"), 1)
        self.assertFalse(any("stop" in command for command in self.commands()))
        settings["EDUGRADE_AI_GRADING_ENABLED"] = "false"
        self.assertEqual(self.execute("--skip-build", "--enable-subjective-grading"), 0)
        self.assertNotIn("--check-subjective-worker-cutover", {part for command in self.commands() for part in command})
        self.assertIn(("stop", RETIRED), self.commands())


if __name__ == "__main__":
    unittest.main()

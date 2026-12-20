import argparse
import contextlib
import hashlib
import importlib.util
import io
import json
import os
import re
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

COMPOSE_ROOT = Path(__file__).resolve().parents[1]
OPS = COMPOSE_ROOT.parent / "cli/edugrade_ops.py"
SPEC = importlib.util.spec_from_file_location("compose_preflight", OPS.with_name("compose_preflight.py"))
PREFLIGHT = importlib.util.module_from_spec(SPEC)
with patch.object(sys, "path", [str(OPS.parent), *sys.path]):
    SPEC.loader.exec_module(PREFLIGHT)
MARKER = "synthetic-credential-that-must-not-appear"
REDIS_TLS_KEY = "EDUGRADE_REDIS_TLS_ENABLED"
REDIS_TLS_TRUE_VALUES = ("1", "t", "T", "true", "True", "TRUE", "\t true \r\n", "\u00a0True\u3000")
REDIS_TLS_FALSE_VALUES = ("0", "f", "F", "false", "False", "FALSE", "", "\t \r\n", "\u2000\u0085", None)
REDIS_TLS_INVALID_VALUES = ("TrUe", "yes", "tr\nue", "\x1ctrue", MARKER)
SYSTEM_ENV = {key: value for key, value in os.environ.items()
              if not key.upper().startswith("EDUGRADE_") and key.upper() != "COMPOSE_PROFILES"}


class PortablePreflightTest(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="edugrade preflight ")
        self.addCleanup(self.temporary.cleanup)
        self.directory = Path(self.temporary.name)
        self.env = self.directory / "deployment.env"
        self.compose = self.directory / "deployment.yml"
        self.compose.write_text("services: {}\n", encoding="utf-8")
        self.settings = dict(re.findall(r"^([A-Z][A-Z0-9_]*)=(.*)$",
                                        (COMPOSE_ROOT / ".env.example").read_text(encoding="utf-8-sig"), re.MULTILINE))
        self.settings.update(
            # 正式部署由学校填写模型与供应商地址，预检夹具使用无联网依赖的值。
            EDUGRADE_AI_MODEL_VERSION="synthetic-managed-vision",
            EDUGRADE_GRADING_MODEL_NAME="synthetic-vision",
            EDUGRADE_GRADING_MODEL_BASE_URL="https://models.example.invalid/v1",
            EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY="synthetic-model-master-key-0000000000000000",
            EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY="synthetic-review-evidence-key-1111111111111111",
            EDUGRADE_GRADING_MODEL_API_KEY="synthetic-grading-model-api-key-2222222222222222",
        )

    def write_settings(self, **overrides):
        # 用 BOM 和带空格路径复现 Windows 管理员写出的部署文件。
        settings = {**self.settings, **overrides}
        self.env.write_text("".join(f"{key}={value}\n" for key, value in settings.items()), encoding="utf-8-sig")

    def run_cli(self, *arguments, environment=None):
        return subprocess.run(
            [sys.executable, "-B", str(OPS), "preflight", "--compose-file", self.compose.name,
             "--env-file", self.env.name, *arguments], cwd=self.directory, env=environment or SYSTEM_ENV,
            text=True, capture_output=True, check=False, timeout=30,
        )

    def run_settings(self, *, environment=None, enable_vector=False, receipts=False):
        with patch.dict(os.environ, environment or {}, clear=True), contextlib.redirect_stderr(io.StringIO()):
            values = PREFLIGHT.load_settings(self.env)
            if receipts:
                values = self.with_receipts(values)
            return PREFLIGHT.check_settings(values, enable_vector)

    def test_split_document_profile_needs_an_independent_tls_endpoint(self):
        endpoint = "https://document-ai-service:8100"
        self.write_settings(COMPOSE_PROFILES="document-ai", EDUGRADE_DOCUMENT_AI_SERVICE_URL=endpoint)
        self.run_settings()
        for profile, url in (("", endpoint), ("document-ai", ""), ("document-ai", "https://grading-agent:8100"),
                             ("", "https://name:secret@document.example"), ("", "http://document.example")):
            with self.subTest(profile=profile, url=url):
                self.write_settings(COMPOSE_PROFILES=profile, EDUGRADE_DOCUMENT_AI_SERVICE_URL=url)
                with self.assertRaises(PREFLIGHT.PreflightError):
                    self.run_settings()

    def test_cli_rejects_bad_settings_before_docker_without_echoing_values(self):
        for key, value, message in (
            ("EDUGRADE_TRUSTED_PROXY_CIDRS", "0.0.0.0/0", "must match the fixed nginx IPv4 address"),
            ("EDUGRADE_COMPOSE_SUBNET", "172.31.24.0/24", "inside the canonical Compose subnet"),
            ("EDUGRADE_POSTGRES_TENANT_RLS", "false", "tenant RLS must be enabled"),
            ("EDUGRADE_AI_PROMPT_VERSION", MARKER, "manifest version"),
            ("EDUGRADE_AI_SERVICE_URL", f"https://user:{MARKER}@grading-agent", "without embedded credentials"),
            ("EDUGRADE_MODEL_CREDENTIAL_KEYS", f"{MARKER},v2:short", "entry 1 must supply a valid key id"),
        ):
            with self.subTest(key=key):
                self.write_settings(**{key: value})
                result = self.run_cli(environment={**SYSTEM_ENV, "PATH": ""})
                self.assertEqual(result.returncode, 1)
                self.assertIn(message, result.stderr)
                self.assertNotIn("Docker daemon", result.stderr)
                self.assertNotIn(MARKER, result.stdout + result.stderr)

    def test_compose_profile_precedence_and_external_key(self):
        self.write_settings(COMPOSE_PROFILES="observability, vector-search")
        for environment in (None, {"COMPOSE_PROFILES": "*"}):
            with self.subTest(environment=environment), self.assertRaisesRegex(PREFLIGHT.PreflightError, "EDUGRADE_QDRANT_API_KEY"):
                self.run_settings(environment=environment)
        self.assertEqual(self.run_settings(environment={"COMPOSE_PROFILES": ""}), ("local", False))
        self.write_settings(EDUGRADE_QDRANT_URL="https://vector.example.invalid")
        with self.assertRaisesRegex(PREFLIGHT.PreflightError, "EDUGRADE_QDRANT_API_KEY"):
            self.run_settings()
        self.write_settings(EDUGRADE_QDRANT_URL="https://vector.example.invalid", EDUGRADE_QDRANT_API_KEY=MARKER)
        self.assertEqual(self.run_settings(), ("local", False))
        self.assertEqual(self.run_settings(enable_vector=True), ("local", True))

    def test_credential_sources_and_legacy_rotation(self):
        self.write_settings(EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY="", EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY_FILE="/run/secrets/model")
        self.assertEqual(self.run_settings(), ("local", False))
        self.write_settings(EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY_FILE="/run/secrets/model")
        with self.assertRaisesRegex(PREFLIGHT.PreflightError, "cannot both be set"):
            self.run_settings()
        self.write_settings(EDUGRADE_MODEL_CREDENTIAL_KEYS=f"legacy-v1:,v2:{MARKER}")
        self.assertEqual(self.run_settings(), ("local", False))
        self.write_settings(EDUGRADE_MODEL_CREDENTIAL_KEYS=f"v2:{MARKER},v3:{MARKER}")
        with self.assertRaisesRegex(PREFLIGHT.PreflightError, "entry 2 repeats a key id or secret"):
            self.run_settings()
        self.write_settings(EDUGRADE_MODEL_CREDENTIAL_KEYS=f"v2:{self.settings['EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY']}")
        with self.assertRaisesRegex(PREFLIGHT.PreflightError, "must use independent secrets"):
            self.run_settings()

    def production_settings(self):
        return {
            **{key: "registry.example.invalid/image@sha256:" + "a" * 64
               for key in PREFLIGHT.RUNTIME_IMAGE_SETTINGS + PREFLIGHT.BASE_IMAGE_SETTINGS},
            **{key: "synthetic-" + key for key in self.settings if key.endswith(("PASSWORD", "SECRET_KEY", "_TOKEN", "_API_KEY"))},
            **dict.fromkeys(("EDUGRADE_SESSION_COOKIE_SECURE", "EDUGRADE_REDIS_TLS_ENABLED",
                             "EDUGRADE_AUTH_LIMITER_FAIL_CLOSED", "EDUGRADE_MINIO_USE_SSL"), "true"),
            "EDUGRADE_ENV": "staging",
            "EDUGRADE_POSTGRES_ADMIN_DSN": "postgres://migration:synthetic@postgres/edugrade?sslmode=require",
            "EDUGRADE_POSTGRES_DSN": "postgres://application:synthetic@postgres/edugrade?sslmode=require",
            "EDUGRADE_MINIO_ROOT_USER": "synthetic-root",
            "EDUGRADE_MINIO_APP_ACCESS_KEY": "synthetic-app",
            "EDUGRADE_CORS_ALLOWED_ORIGINS": "https://admin.example.invalid",
            "EDUGRADE_GRADING_MODEL_BASE_URL": "https://models.example.invalid/v1",
            "EDUGRADE_INTERNAL_API_BASE_URL": "https://api-gateway:8443",
            "EDUGRADE_INTERNAL_TLS_PORT": "8443",
            "EDUGRADE_INTERNAL_TLS_CERT_FILE": "/run/secrets/api-tls/server.crt",
            "EDUGRADE_INTERNAL_TLS_KEY_FILE": "/run/secrets/api-tls/server.key",
            "EDUGRADE_BARCODE_HMAC_KEYS": "fixture:synthetic-barcode-hmac-33333333333333333333333333",
        }

    def test_school_only_credentials_are_optional_but_partial_global_connections_fail(self):
        fields = ("EDUGRADE_GRADING_MODEL_BASE_URL", "EDUGRADE_GRADING_MODEL_NAME",
                  "EDUGRADE_AI_MODEL_VERSION", "EDUGRADE_GRADING_MODEL_API_KEY")
        blank = dict.fromkeys(fields, "")
        self.write_settings(**{**self.production_settings(), **blank})
        self.assertEqual(self.run_settings(receipts=True), ("staging", False))
        for name in fields:
            with self.subTest(name=name):
                self.write_settings(**{name: ""})
                with self.assertRaisesRegex(PREFLIGHT.PreflightError, name):
                    self.run_settings()
        self.write_settings(**blank, EDUGRADE_AI_ADAPTER_TYPE="dashscope_native")
        with self.assertRaisesRegex(PREFLIGHT.PreflightError, "Global grading API"):
            self.run_settings()

    def test_only_test_environment_accepts_http_protocol_stubs(self):
        for endpoint in ("http://[::1]:8090/v1", "http://model-stub:8087/v1"):
            with self.subTest(endpoint=endpoint):
                self.write_settings(EDUGRADE_ENV="test", EDUGRADE_GRADING_MODEL_BASE_URL=endpoint)
                self.assertEqual(self.run_settings(), ("test", False))
                self.write_settings(**{**self.production_settings(), "EDUGRADE_GRADING_MODEL_BASE_URL": endpoint})
                with self.assertRaisesRegex(PREFLIGHT.PreflightError, "transport must use HTTPS"):
                    self.run_settings()
        for endpoint in ("https://127.0.0.1/v1", "https://localhost/v1", "https://user:secret@models.example/v1"):
            with self.subTest(endpoint=endpoint):
                self.write_settings(EDUGRADE_GRADING_MODEL_BASE_URL=endpoint)
                with self.assertRaisesRegex(PREFLIGHT.PreflightError, "public HTTPS"):
                    self.run_settings()

    def test_production_digest_and_local_profile_gates(self):
        settings = self.production_settings()
        self.write_settings(**settings)
        self.assertEqual(self.run_settings(receipts=True), ("staging", False))
        with self.assertRaisesRegex(PREFLIGHT.PreflightError, "EDUGRADE_QDRANT_IMAGE"):
            self.run_settings(enable_vector=True)
        settings["EDUGRADE_GRADING_MODEL_BASE_URL"] = "http://models.example.invalid/v1"
        settings["EDUGRADE_DB_MIGRATE_IMAGE"] = "registry.example.invalid/migrate:release"
        settings["EDUGRADE_PAPER_FORMULA_WORKER_IMAGE"] = "registry.example.invalid/formula:release"
        self.write_settings(**settings)
        with self.assertRaises(PREFLIGHT.PreflightError) as failure:
            self.run_settings()
        for diagnostic in ("transport must use HTTPS with a public address", "EDUGRADE_DB_MIGRATE_IMAGE", "EDUGRADE_PAPER_FORMULA_WORKER_IMAGE"):
            self.assertIn(diagnostic, str(failure.exception))

    def test_student_profile_checks_deployment_settings_only_when_enabled(self):
        settings = self.production_settings()
        self.write_settings(**settings, COMPOSE_PROFILES="student-portal")
        with self.assertRaisesRegex(PREFLIGHT.PreflightError, "EDUGRADE_STUDENT_PORTAL_IMAGE"):
            self.run_settings()
        self.assertEqual(self.run_settings(environment={"COMPOSE_PROFILES": ""}, receipts=True), ("staging", False))
        settings["EDUGRADE_STUDENT_PORTAL_IMAGE"] = settings["EDUGRADE_WEB_ADMIN_IMAGE"]
        self.write_settings(**settings, COMPOSE_PROFILES="student-portal")
        self.assertEqual(self.run_settings(receipts=True), ("staging", False))
        for key, value, diagnostic in (
            ("EDUGRADE_STUDENT_PROXY_IP", self.settings["EDUGRADE_PROXY_IP"], "must be a free address"),
            ("EDUGRADE_STUDENT_PROXY_IP", "172.30.25.11", "must be a free address"),
            ("EDUGRADE_STUDENT_PROXY_IP", "172.30.24.1", "must be a free address"),
            ("EDUGRADE_STUDENT_EDGE_PORT", "65536", "must be a valid TCP port"),
            ("EDUGRADE_STUDENT_DEVICE_COOKIE_NAME", self.settings["EDUGRADE_SESSION_COOKIE_NAME"], "must be distinct"),
            ("EDUGRADE_STUDENT_SESSION_COOKIE_NAME", "invalid cookie name", "must be valid HTTP tokens"),
        ):
            with self.subTest(key=key, value=value), self.assertRaisesRegex(PREFLIGHT.PreflightError, diagnostic):
                self.write_settings(**settings, COMPOSE_PROFILES="student-portal", **{key: value})
                self.run_settings()

    def test_redis_tls_settings_match_the_gateway(self):
        settings = {**self.settings, **self.production_settings(), "COMPOSE_PROFILES": ""}
        settings.pop(REDIS_TLS_KEY)
        for value in REDIS_TLS_TRUE_VALUES:
            with self.subTest(value=value):
                verified = self.with_receipts({**settings, REDIS_TLS_KEY: value})
                self.assertEqual(PREFLIGHT.check_settings(verified, False), ("staging", False))
        for value in REDIS_TLS_FALSE_VALUES:
            with self.subTest(value=value):
                values = settings if value is None else {**settings, REDIS_TLS_KEY: value}
                with self.assertRaisesRegex(PREFLIGHT.PreflightError, "Redis TLS must be enabled"):
                    PREFLIGHT.check_settings(values, False)
                self.assertEqual(PREFLIGHT.check_settings({**values, "EDUGRADE_ENV": "local"}, False), ("local", False))
        for value in REDIS_TLS_INVALID_VALUES:
            with self.subTest(value=value):
                values = {**settings, REDIS_TLS_KEY: value, "EDUGRADE_ENV": "local"}
                with self.assertRaisesRegex(PREFLIGHT.PreflightError, f"{REDIS_TLS_KEY} must be a valid boolean") as failure:
                    PREFLIGHT.check_settings(values, False)
                self.assertNotIn(MARKER, str(failure.exception))

    def test_docker_failure_stops_before_later_calls_and_discards_config_streams(self):
        for failed_call, message in enumerate(("Docker daemon is not available", "Docker Compose is not available",
                                               "Docker Compose configuration is invalid"), 1):
            with self.subTest(failed_call=failed_call):
                results = [subprocess.CompletedProcess([], 0)] * (failed_call - 1)
                results.append(subprocess.CompletedProcess([], 1))
                with (
                    patch.object(PREFLIGHT.subprocess, "run", side_effect=results) as docker,
                    self.assertRaisesRegex(PREFLIGHT.PreflightError, message),
                ):
                    PREFLIGHT.check_docker(self.compose, self.env, self.settings, False, True)
                self.assertEqual(docker.call_count, failed_call)
                if failed_call == 3:
                    args, options = docker.call_args
                    self.assertEqual(args[0][-2:], ["config", "--quiet"])
                    self.assertEqual(options["cwd"], self.directory)
                    self.assertEqual(options["stdout"], subprocess.DEVNULL)
                    self.assertEqual(options["stderr"], subprocess.DEVNULL)

    def test_docker_cache_check_deduplicates_and_reports_setting_names(self):
        settings = dict.fromkeys(PREFLIGHT.BASE_IMAGE_SETTINGS, MARKER)
        for strict in (False, True):
            with self.subTest(strict=strict), contextlib.redirect_stderr(io.StringIO()) as diagnostics:
                results = [subprocess.CompletedProcess([], 0)] * 3 + [subprocess.CompletedProcess([], 1)]
                with patch.object(PREFLIGHT.subprocess, "run", side_effect=results) as docker:
                    if strict:
                        with self.assertRaises(PREFLIGHT.PreflightError) as failure:
                            PREFLIGHT.check_docker(self.compose, self.env, settings, True, True)
                        message = str(failure.exception)
                    else:
                        PREFLIGHT.check_docker(self.compose, self.env, settings, True, False)
                        message = diagnostics.getvalue()
                commands = [call.args[0] for call in docker.call_args_list]
                self.assertEqual(len(commands), 4)
                self.assertEqual(commands[2][-4:], ["--profile", "vector-search", "config", "--quiet"])
                self.assertEqual(commands[3], ["docker", "image", "inspect", "--", MARKER])
                self.assertIn("EDUGRADE_GO_BUILD_IMAGE", message)
                self.assertIn("EDUGRADE_MATH_PYTHON_IMAGE", message)
                self.assertNotIn(MARKER, message)

    def test_overlay_preflight_checks_resolved_files_and_redacts_failures(self):
        self.write_settings(EDUGRADE_GRADING_AGENT_TOKEN="", EDUGRADE_MATH_VERIFY_TOKEN="")
        first = self.directory / "first overlay.yml"
        second = self.directory / "second overlay.yml"
        for overlay in (first, second):
            overlay.write_text("services: {}\n", encoding="utf-8")
        grading_file = self.directory / f"{MARKER}-grading"
        math_file = self.directory / "math token"
        grading_file.write_bytes((MARKER + "\r\n").encode("utf-8"))
        math_file.write_text("synthetic-independent-math-token-00000000", encoding="utf-8")
        grading = {"environment": {"EDUGRADE_GRADING_AGENT_TOKEN_FILE": "/run/secrets/grading-token"},
                   "secrets": [{"source": "grading", "target": "grading-token"}]}
        math = {"environment": {"EDUGRADE_MATH_VERIFY_TOKEN_FILE": "/run/secrets/math-token"},
                "secrets": ["math-token"]}
        config = {"services": {"api-gateway": grading, "edugrade-worker": grading, "grading-agent": grading,
                               "math-verification-worker": math, "ocr-worker": math, "math-recognition-worker": math},
                  "secrets": {"grading": {"file": grading_file.name}, "math-token": {"file": str(math_file)}}}
        parser = argparse.ArgumentParser()
        PREFLIGHT.add_cli_arguments(parser)
        args = parser.parse_args(["--compose-file", str(self.compose), "--env-file", str(self.env),
                                  "--compose-overlay", str(first), "--compose-overlay", str(second)])

        def fake_docker(command, **options):
            if command[-3:] == ["config", "--format", "json"]:
                self.assertEqual(command[1:9], ["compose", "--env-file", str(self.env), "-f", str(self.compose),
                                                 "-f", str(first), "-f"])
                self.assertEqual(command[9:12], [str(second), "--profile", "*"])
                self.assertEqual(options["stderr"], subprocess.DEVNULL)
                return subprocess.CompletedProcess(command, 0, json.dumps(config), MARKER)
            return subprocess.CompletedProcess(command, 0)

        def run(expected=None):
            with (patch.dict(os.environ, {}, clear=True), patch.object(PREFLIGHT.subprocess, "run", side_effect=fake_docker) as docker,
                  contextlib.redirect_stdout(io.StringIO()) as output, contextlib.redirect_stderr(io.StringIO()) as errors):
                if expected:
                    with self.assertRaises(SystemExit) as stopped:
                        PREFLIGHT.run_cli(parser, args)
                    self.assertEqual(stopped.exception.code, 1)
                    self.assertEqual(docker.call_count, 1)
                    self.assertIn(expected, errors.getvalue())
                else:
                    PREFLIGHT.run_cli(parser, args)
                    self.assertIn("preflight passed", output.getvalue())
            self.assertNotIn(MARKER, output.getvalue() + errors.getvalue())

        run()
        config["services"]["edugrade-worker"] = {"environment": {"EDUGRADE_GRADING_AGENT_TOKEN": MARKER}}
        run("must read the credential from a mounted file")
        config["services"]["edugrade-worker"] = grading
        math_file.write_text(MARKER, encoding="utf-8")
        run("tokens must be different")
        math_file.write_bytes(b"some\nother\nsecret")
        run("must contain one non-empty credential")
        math_file.unlink()
        run("Cannot read the UTF-8 Compose secret")
        math["secrets"] = []
        run("must point to a file-backed secret")
        math["environment"]["EDUGRADE_MATH_VERIFY_TOKEN"] = MARKER
        run("cannot both be set")

    def receipt_mounts(self):
        password = self.directory / "grading password"
        cipher = self.directory / "grading key"
        password.write_text("1" * 64, encoding="ascii")
        cipher.write_text("2" * 64, encoding="ascii")
        password_file = "EDUGRADE_GRADING_RECEIPT_REDIS_PASSWORD_FILE"
        cipher_file = "EDUGRADE_GRADING_RECEIPT_KEY_FILE"
        redis = {"environment": {password_file: "/run/secrets/account", "EDUGRADE_REDIS_TLS_ENABLED": "true"},
                 "secrets": ["account"]}
        agent = {"environment": {password_file: "/run/secrets/account", cipher_file: "/run/secrets/key",
                                 "EDUGRADE_GRADING_RECEIPT_REDIS_HOST": "redis",
                                 "EDUGRADE_GRADING_RECEIPT_REDIS_CA_FILE": "/run/secrets/redis-ca/ca.crt"},
                 "secrets": ["account", "key"]}
        services = {"redis": redis, "grading-agent": agent}
        secrets = {"account": {"file": str(password)}, "key": {"file": str(cipher)}}
        return services, secrets

    def with_receipts(self, values):
        services, secrets = self.receipt_mounts()
        return PREFLIGHT.effective_secret_settings(values, services, secrets, self.directory)

    def test_production_single_worker_requires_receipts_even_after_env_override(self):
        for env in ("production", "staging", "other"):
            with self.subTest(env=env):
                self.write_settings(**{**self.production_settings(), "EDUGRADE_ENV": env,
                                       "_shared_grading_receipts": "true", "EDUGRADE_GRADING_AGENT_WORKERS": "1"})
                with self.assertRaisesRegex(PREFLIGHT.PreflightError, "Production grading requires"):
                    self.run_settings()
                self.assertEqual(self.run_settings(receipts=True), (env, False))
                services, secrets = self.receipt_mounts()
                services["grading-agent"]["environment"]["EDUGRADE_ENV"] = "local"
                with self.assertRaisesRegex(PREFLIGHT.ComposeSecretError, "EDUGRADE_ENV"):
                    PREFLIGHT.effective_secret_settings(PREFLIGHT.load_settings(self.env), services, secrets, self.directory)

    def test_receipt_overlay_checks_mounted_identity_before_multi_process_start(self):
        self.write_settings(EDUGRADE_GRADING_AGENT_WORKERS="2")
        values = PREFLIGHT.load_settings(self.env)
        with self.assertRaisesRegex(PREFLIGHT.PreflightError, "Multiple grading workers"):
            PREFLIGHT.check_settings({**values, "_shared_grading_receipts": "true"}, False)
        services, secrets = self.receipt_mounts()
        redis, agent = services["redis"], services["grading-agent"]
        password_file = "EDUGRADE_GRADING_RECEIPT_REDIS_PASSWORD_FILE"
        cipher_file = "EDUGRADE_GRADING_RECEIPT_KEY_FILE"

        def effective():
            return PREFLIGHT.effective_secret_settings(values, services, secrets, self.directory)

        self.assertEqual(PREFLIGHT.check_settings(effective(), False), ("local", False))
        for env, field, override in ((redis["environment"], "EDUGRADE_REDIS_TLS_ENABLED", "false"),
                                     (redis["environment"], password_file, "/run/secrets/missing"),
                                     (agent["environment"], password_file, "/run/secrets/key"),
                                     (agent["environment"], cipher_file, "/run/secrets/account")):
            with self.subTest(field=field, override=override), patch.dict(env, {field: override}):
                with self.assertRaises(PREFLIGHT.ComposeSecretError) as failure:
                    effective()
                self.assertNotIn("1" * 64, str(failure.exception))
                self.assertNotIn("2" * 64, str(failure.exception))

    def test_redis_overlay_validates_file_and_exact_acl_identity(self):
        password = self.directory / f"{MARKER}-redis-secret"
        password.write_bytes((MARKER + " edge \r\n").encode())
        redis = {"environment": {"EDUGRADE_REDIS_USERNAME": "edugrade-api",
                                 "EDUGRADE_REDIS_PASSWORD_FILE": "/run/secrets/redis-password"},
                 "secrets": ["redis-password"]}
        gateway = {"environment": redis["environment"].copy(), "secrets": redis["secrets"][:]}
        services = {"redis": redis, "api-gateway": gateway}
        secrets = {"redis-password": {"file": str(password)}}
        values = {**self.settings, **self.production_settings(), "EDUGRADE_REDIS_PASSWORD": "",
                  "EDUGRADE_REDIS_USERNAME": "unenforced-inline-user", "COMPOSE_PROFILES": ""}

        def resolve():
            return PREFLIGHT.effective_secret_settings(values, services, secrets, self.directory)

        effective = resolve()
        self.assertEqual(effective["EDUGRADE_REDIS_PASSWORD"], MARKER + " edge ")
        self.assertEqual(effective["EDUGRADE_REDIS_USERNAME"], "edugrade-api")
        self.assertEqual(PREFLIGHT.check_settings(self.with_receipts(effective), False), ("staging", False))
        password.write_text("change_me_redis_demo", encoding="utf-8")
        with self.assertRaisesRegex(PREFLIGHT.PreflightError, "Redis example password must be replaced"):
            PREFLIGHT.check_settings(resolve(), False)

        for server_user, client_user in (("edugrade-api", "EduGrade-api"), ("default", "default"), (MARKER + "!", MARKER + "!")):
            with self.subTest(server_user=server_user, client_user=client_user):
                redis["environment"]["EDUGRADE_REDIS_USERNAME"] = server_user
                gateway["environment"]["EDUGRADE_REDIS_USERNAME"] = client_user
                with self.assertRaisesRegex(PREFLIGHT.ComposeSecretError, "must use the same valid EDUGRADE_REDIS_USERNAME") as failure:
                    resolve()
                self.assertNotIn(MARKER, str(failure.exception))
        redis["environment"]["EDUGRADE_REDIS_USERNAME"] = gateway["environment"]["EDUGRADE_REDIS_USERNAME"] = "edugrade-api"
        gateway["environment"]["EDUGRADE_REDIS_PASSWORD"] = " "
        with self.assertRaisesRegex(PREFLIGHT.ComposeSecretError, "cannot both be set"):
            resolve()
        gateway["environment"].pop("EDUGRADE_REDIS_PASSWORD")
        password.unlink()
        with self.assertRaisesRegex(PREFLIGHT.ComposeSecretError, "Cannot read the UTF-8 Compose secret") as failure:
            resolve()
        self.assertNotIn(MARKER, str(failure.exception))

    @unittest.skipUnless(os.name == "posix", "POSIX Redis runtime fixture")
    def test_redis_runtime_uses_exact_password_for_acl_and_probe(self):
        password = self.directory / f"{MARKER}-redis-secret"
        script = COMPOSE_ROOT / "redis/redis-runtime.sh"
        binaries = self.directory / "redis commands"
        binaries.mkdir()
        arguments = self.directory / "probe arguments"
        server = binaries / "redis-server"
        cli = binaries / "redis-cli"
        server.write_text("#!/bin/sh\nprintf '%s\n' \"$@\"\n", encoding="ascii")
        cli.write_text("#!/bin/sh\nprintf '%s\n' \"$@\" > \"$REDIS_TEST_ARGUMENTS\"\n"
                       "[ \"$REDISCLI_AUTH\" = \"$REDIS_TEST_PASSWORD\" ] || exit 1\nprintf 'PONG\n'\n", encoding="ascii")
        server.chmod(0o700)
        cli.chmod(0o700)
        environment = {
            "PATH": os.pathsep.join((str(binaries), os.defpath)),
            "TMPDIR": str(self.directory),
            "EDUGRADE_REDIS_USERNAME": "edugrade-api",
            "REDIS_TEST_ARGUMENTS": str(arguments),
            "REDIS_TEST_PASSWORD": MARKER + " edge ",
        }

        def run(action, expected=0, **overrides):
            result = subprocess.run(["sh", str(script), action], env={**environment, **overrides},
                                    text=True, capture_output=True, check=False, timeout=5)
            self.assertNotIn(MARKER, result.stdout + result.stderr)
            self.assertEqual(result.returncode, expected, result.stderr)
            return result

        password.write_bytes((environment["REDIS_TEST_PASSWORD"] + "\r\n").encode())
        file_settings = {"EDUGRADE_REDIS_PASSWORD_FILE": str(password), "EDUGRADE_REDIS_TLS_ENABLED": "true"}
        tls_server = run("serve", **file_settings)
        self.assertIn("--tls-port\n6379\n", tls_server.stdout)
        self.assertIn("--tls-auth-clients\nno\n", tls_server.stdout)
        acl = self.directory / "users.acl"
        digest = hashlib.sha256(environment["REDIS_TEST_PASSWORD"].encode()).hexdigest()
        self.assertEqual(acl.read_text(), f"user default off\nuser edugrade-api on #{digest} ~* +@all -@admin -@dangerous\n")
        self.assertEqual(acl.stat().st_mode & 0o777, 0o600)
        grading_secret = self.directory / "grading redis password"
        grading_secret.write_bytes(b"a" * 64 + b"\r\n")
        grading = {"EDUGRADE_GRADING_RECEIPT_REDIS_PASSWORD_FILE": str(grading_secret)}
        run("serve", **file_settings, **grading)
        self.assertEqual(acl.read_text().splitlines()[-1], "user edugrade-grading on #"
                         + hashlib.sha256(b"a" * 64).hexdigest() + " ~edugrade:grading:receipt:* +ping +get +set +del +eval")
        self.assertIn("require Redis TLS", run("serve", 1, EDUGRADE_REDIS_PASSWORD_FILE=str(password), **grading).stderr)
        self.assertIn("must differ", run("serve", 1, **file_settings, **grading, EDUGRADE_REDIS_USERNAME="edugrade-grading").stderr)
        for bad in (b"abc", b"a" * 63 + b"\x00", b"b" * 66, b"c" * 64 + b"\nX"):
            grading_secret.write_bytes(bad)
            with self.subTest(bad_length=len(bad)):
                run("serve", 1, **file_settings, **grading)
        run("health", **file_settings, EDUGRADE_REDIS_TLS_SERVER_NAME="redis.internal")
        probe_args = arguments.read_text().splitlines()
        self.assertEqual(probe_args, ["--user", "edugrade-api", "--tls", "--cacert", "/run/secrets/redis/ca.crt",
                                      "--sni", "redis.internal", "-h", "redis", "ping"])
        self.assertNotIn(MARKER, arguments.read_text())

        inline = {"EDUGRADE_REDIS_PASSWORD": environment["REDIS_TEST_PASSWORD"]}
        self.assertNotIn("--tls-port", run("serve", **inline).stdout)
        run("health", **inline)
        self.assertEqual(arguments.read_text().splitlines(), ["--user", "edugrade-api", "ping"])
        # 同一个值同时决定 Redis 的监听端口和探针的连接方式。
        for enabled, spellings in ((True, REDIS_TLS_TRUE_VALUES), (False, REDIS_TLS_FALSE_VALUES)):
            for value in spellings:
                with self.subTest(value=value):
                    settings = inline if value is None else {**inline, REDIS_TLS_KEY: value}
                    self.assertEqual("--tls-port\n" in run("serve", **settings).stdout, enabled)
                    run("health", **settings)
                    self.assertEqual("--tls" in arguments.read_text().splitlines(), enabled)
        for value in REDIS_TLS_INVALID_VALUES:
            with self.subTest(value=value):
                for action in ("serve", "health"):
                    result = run(action, 1, **{**inline, REDIS_TLS_KEY: value})
                    self.assertIn(f"{REDIS_TLS_KEY} must be a valid boolean", result.stderr)
        run("health", 1, **inline, REDIS_TEST_PASSWORD="synthetic-wrong-password")
        for action in ("serve", "health"):
            self.assertIn("must name a dedicated ACL user", run(action, 1, **inline, EDUGRADE_REDIS_USERNAME="default").stderr)
            self.assertIn("Set only one", run(action, 1, **file_settings, **inline).stderr)
        for raw in (b"", b"\x00abc", b"two\nlines", b"x" * 8193):
            with self.subTest(size=len(raw)):
                password.write_bytes(raw)
                self.assertIn("must contain one non-empty credential", run("serve", 1, **file_settings).stderr)
        password.unlink()
        self.assertIn("Cannot read EDUGRADE_REDIS_PASSWORD_FILE", run("health", 1, **file_settings).stderr)

    @unittest.skipIf(os.name == "nt", "POSIX Docker executable fixture")
    def test_cli_suppresses_expanded_config_on_compose_failure(self):
        self.write_settings()
        docker = self.directory / "docker"
        docker.write_text(
            "#!/bin/sh\n"
            "case \"$*\" in\n"
            "  version*) echo 'Docker server fixture';;\n"
            "  'compose version') echo 'Docker Compose fixture';;\n"
            "  *'config --quiet')\n"
            f"    echo '{MARKER}'; echo '{MARKER}' >&2; exit 2;;\n"
            "  *) exit 99;;\n"
            "esac\n",
            encoding="ascii",
        )
        docker.chmod(0o700)
        result = self.run_cli(environment={**SYSTEM_ENV, "PATH": str(self.directory)})
        self.assertEqual(result.returncode, 1)
        self.assertIn("Docker Compose configuration is invalid.", result.stderr)
        self.assertNotIn(MARKER, result.stdout + result.stderr)

    @unittest.skipUnless(os.name == "posix", "POSIX shell adapter")
    def test_shell_wrapper_forwards_relative_paths_and_profile(self):
        self.write_settings()
        wrapper = COMPOSE_ROOT / "scripts/preflight.sh"
        result = subprocess.run(
            ["sh", str(wrapper), "--compose-file", self.compose.name,
             "--env-file", self.env.name, "--enable-vector-search"],
            cwd=self.directory, env=SYSTEM_ENV, text=True, capture_output=True, check=False, timeout=30,
        )
        self.assertEqual(1, result.returncode)
        self.assertIn("EDUGRADE_QDRANT_API_KEY", result.stderr)
        self.assertNotIn("Docker daemon", result.stderr)

    @unittest.skipUnless(os.name == "nt", "Windows PowerShell adapter")
    def test_windows_wrapper_preserves_diagnostics_and_docker_boundary(self):
        powershell = Path(os.environ["SystemRoot"]) / "System32/WindowsPowerShell/v1.0/powershell.exe"
        launcher = [str(powershell), "-NoProfile", "-ExecutionPolicy", "Bypass", "-File"]
        scripts = COMPOSE_ROOT / "scripts"
        docker = self.directory / "fixture commands"
        log = self.directory / "docker.log"
        script = self.directory / "run wrapper.ps1"
        script.write_text(
            "param([string]$Preflight, [string]$ComposeFile, [string]$EnvFile)\n"
            "try { & $Preflight -ComposeFile $ComposeFile -EnvFile $EnvFile; exit 0 }\n"
            "catch { Write-Output $_.Exception.Message; exit 1 }\n",
            encoding="ascii",
        )
        setup = self.directory / "setup fixture.ps1"
        setup.write_text("param($Fixture,$Directory)\n. $Fixture\nNew-PreflightDockerFixture $Directory\n", encoding="ascii")
        subprocess.run([*launcher, str(setup), str(scripts / "tests/preflight-docker-fixture.ps1"), str(docker)],
                       env=SYSTEM_ENV, capture_output=True, check=True, timeout=30)
        environment = {**SYSTEM_ENV, "EDUGRADE_TEST_DOCKER_LOG": str(log),
                       "PATH": os.pathsep.join((str(docker), str(Path(sys.executable).parent), SYSTEM_ENV["PATH"]))}
        for changes, expected in (
            ({}, None),
            ({"COMPOSE_PROFILES": "vector-search"}, "EDUGRADE_QDRANT_API_KEY"),
            ({"EDUGRADE_POSTGRES_TENANT_RLS": "false"}, "tenant RLS must be enabled"),
            ({"EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY": self.settings["EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY"]}, "must use independent secrets"),
            ({"EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY": "密" * 11, "EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY": "🔒" * 16}, None),
            ({"EDUGRADE_MODEL_CREDENTIAL_KEYS": f"{MARKER},v2:short"}, "entry 1 must supply a valid key id"),
            ({"EDUGRADE_AI_SERVICE_URL": f"https://model:{MARKER}@invalid.example"}, "without embedded credentials"),
            (self.production_settings(), "Production grading requires"),
            ({**self.production_settings(), "EDUGRADE_API_GATEWAY_IMAGE": "registry.example.invalid/app:release"},
             "EDUGRADE_API_GATEWAY_IMAGE must be pinned"),
        ):
            with self.subTest(expected=expected):
                self.write_settings(**changes)
                log.write_text("", encoding="ascii")
                result = subprocess.run(
                    [*launcher, str(script), str(scripts / "preflight.ps1"), str(self.compose), str(self.env)],
                    env=environment, capture_output=True,
                    text=True, check=False, timeout=30,
                )
                self.assertEqual(result.returncode, 1 if expected else 0, result.stdout + result.stderr)
                self.assertIn(expected or "EduGrade deployment preflight passed", result.stdout + result.stderr)
                self.assertNotIn(MARKER, result.stdout + result.stderr)
                if expected:
                    self.assertEqual(log.read_text(encoding="ascii"), "")
                    with self.assertRaisesRegex(PREFLIGHT.PreflightError, expected):
                        self.run_settings()
                else:
                    self.assertIn(" config --quiet", log.read_text(encoding="ascii"))
                    self.run_settings()


if __name__ == "__main__":
    unittest.main()

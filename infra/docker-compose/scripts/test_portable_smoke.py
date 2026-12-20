"""通过本地 HTTP 验证运维命令和原有包装入口。"""

import json
import os
import shutil
import subprocess
import sys
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

SCRIPTS = Path(__file__).resolve().parent
OPS = SCRIPTS.parents[1] / "cli/edugrade_ops.py"
PASSWORD = "synthetic-smoke-secret"
COOKIE_VALUE = "synthetic-session"
PROBE_ROUTES = ["/api-edge/health/live", "/api-edge/health/ready", "/public-edge/health",
                "/public-edge/backend-health", "/public-edge/"]
LOGIN = "/api-edge/api/v1/auth/login"
USER = "/api-edge/api/v1/auth/me"
SYSTEM = "/api-edge/api/v1/system/status"


class SmokeHTTPFixture(BaseHTTPRequestHandler):
    def log_message(self, _template, *_arguments):
        pass

    def reply(self, code, headers=None):
        self.send_response(code)
        for name, value in (headers or {}).items():
            self.send_header(name, value)
        self.send_header("Content-Length", "0")
        self.end_headers()

    def do_GET(self):
        self.server.calls.append((self.command, self.path, self.headers.get("Cookie")))
        if self.path in (USER, SYSTEM):
            if self.headers.get("Cookie") != f"fixture_session={COOKIE_VALUE}":
                self.reply(401)
                return
        elif self.path not in PROBE_ROUTES or self.headers.get("Cookie"):
            self.reply(404)
            return
        self.reply(503 if self.path == self.server.unavailable else 200)

    def do_POST(self):
        self.server.calls.append((self.command, self.path, self.headers.get("Cookie")))
        if self.path != LOGIN:
            self.reply(404)
            return
        credentials = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if (credentials != {"tenant_code": "demo", "username": "fixture", "password": PASSWORD}
                or self.headers.get_content_type() != "application/json"):
            self.reply(401)
            return
        if self.server.redirect:
            self.reply(307, {"Location": self.server.redirect})
            return
        cookie = f"fixture_session={COOKIE_VALUE}; Path=/"
        if self.server.http_only:
            cookie += "; HttpOnly"
        self.reply(200, {"Set-Cookie": cookie})


class PortableSmokeTest(unittest.TestCase):
    def setUp(self):
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), SmokeHTTPFixture)
        self.server.calls = []
        self.server.unavailable = None
        self.server.redirect = None
        self.server.http_only = True
        self.thread = threading.Thread(target=self.server.serve_forever, kwargs={"poll_interval": 0.01}, daemon=True)
        self.thread.start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.thread.join, 5)
        self.addCleanup(self.server.shutdown)
        self.origin = f"http://127.0.0.1:{self.server.server_port}"
        self.cli_options = ("--api-url", self.origin + "/api-edge/", "--public-url", self.origin + "/public-edge/")
        self.environment = {key: value for key, value in os.environ.items()
                            if not key.upper().startswith("EDUGRADE_SMOKE_")
                            and key.upper() != "EDUGRADE_SESSION_COOKIE_NAME"
                            and not key.lower().endswith("_proxy")}
        self.credentials = {
            "EDUGRADE_SMOKE_TENANT_CODE": "demo",
            "EDUGRADE_SMOKE_USERNAME": "fixture",
            "EDUGRADE_SMOKE_PASSWORD": PASSWORD,
            "EDUGRADE_SESSION_COOKIE_NAME": "fixture_session",
        }

    def execute(self, command, environment=None):
        result = subprocess.run(command, env={**self.environment, **(environment or {})}, text=True,
                                capture_output=True, timeout=30, check=False)
        # 失败正文和回执均不应出现在运维日志中。
        output = result.stdout + result.stderr
        self.assertNotIn(PASSWORD, output)
        self.assertNotIn(COOKIE_VALUE, output)
        return result

    def cli(self, *args, environment=None):
        return self.execute([sys.executable, "-B", str(OPS), "smoke", *self.cli_options, *args], environment)

    def paths(self):
        return [path for _, path, _ in self.server.calls]

    def test_anonymous_and_skip_public(self):
        result = self.cli()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("Authenticated smoke test skipped", result.stdout)
        self.assertEqual(self.paths(), PROBE_ROUTES)
        self.server.calls.clear()
        result = self.cli("--skip-public", "--public-url", "unused")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.paths(), PROBE_ROUTES[:2])

    def test_login_reuses_only_http_only_cookie_for_gateway(self):
        result = self.cli(environment=self.credentials)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.paths(), PROBE_ROUTES + [LOGIN, USER, SYSTEM])
        self.assertEqual(self.server.calls[-3], ("POST", LOGIN, None))
        self.assertEqual(self.server.calls[-2:], [
            ("GET", USER, f"fixture_session={COOKIE_VALUE}"), ("GET", SYSTEM, f"fixture_session={COOKIE_VALUE}"),
        ])

    def test_loopback_probes_and_session_ignore_ambient_proxy(self):
        # 夹具也充当环境代理。如果客户端经过代理，HTTP 请求目标会变成完整 URL，夹具返回 404。
        environment = {**self.credentials, "http_proxy": self.origin}
        result = self.cli(environment=environment)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.paths(), PROBE_ROUTES + [LOGIN, USER, SYSTEM])

    def test_non_http_only_session_stops_at_login(self):
        self.server.http_only = False
        result = self.cli(environment=self.credentials)
        self.assertEqual(result.returncode, 1)
        self.assertIn("expected HttpOnly session cookie", result.stderr)
        self.assertEqual(self.paths(), PROBE_ROUTES + [LOGIN])

    def test_partial_credentials_and_remote_plaintext_are_rejected_before_request(self):
        partial = self.cli(environment={"EDUGRADE_SMOKE_TENANT_CODE": "demo"})
        self.assertEqual(partial.returncode, 1)
        self.assertIn("requires tenant, username, and password together", partial.stderr)
        remote = self.cli("--api-url", "http://example.invalid", environment=self.credentials)
        self.assertEqual(remote.returncode, 1)
        self.assertIn("requires HTTPS outside loopback", remote.stderr)
        self.assertEqual(self.paths(), [])

    def test_unavailable_probe_stops_before_login(self):
        self.server.unavailable = PROBE_ROUTES[1]
        result = self.cli(environment=self.credentials)
        self.assertEqual(result.returncode, 1)
        self.assertIn("API readiness returned HTTP 503", result.stderr)
        self.assertEqual(self.paths(), PROBE_ROUTES[:2])

    def test_gateway_login_redirect_is_not_followed(self):
        self.server.redirect = self.origin + "/public-edge/"
        result = self.cli(environment=self.credentials)
        self.assertEqual(result.returncode, 1)
        self.assertIn("Authenticated smoke login returned HTTP 307", result.stderr)
        self.assertEqual(self.paths(), PROBE_ROUTES + [LOGIN])

    @unittest.skipUnless(os.name == "nt", "Windows PowerShell adapters")
    def test_windows_wrappers_preserve_explicit_options(self):
        executables = [shutil.which(name) for name in ("powershell.exe", "pwsh.exe")]
        for executable in filter(None, executables):
            with self.subTest(executable=Path(executable).name):
                self.server.calls.clear()
                result = self.execute([
                    executable, "-NoLogo", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File",
                    str(SCRIPTS / "smoke-test.ps1"), "-ApiUrl", self.origin + "/api-edge",
                    "-PublicUrl", "unused", "-SkipPublic", "-TenantCode", "demo", "-Username", "fixture",
                    "-SessionCookieName", "fixture_session",
                ], {"EDUGRADE_SMOKE_PASSWORD": PASSWORD})
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(self.paths(), PROBE_ROUTES[:2] + [LOGIN, USER, SYSTEM])

    @unittest.skipUnless(os.name == "posix", "POSIX shell adapter")
    def test_shell_wrapper_uses_the_same_authenticated_checks(self):
        result = self.execute(["sh", str(SCRIPTS / "smoke-test.sh"), *self.cli_options], self.credentials)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.paths(), PROBE_ROUTES + [LOGIN, USER, SYSTEM])


if __name__ == "__main__":
    unittest.main(testRunner=unittest.TextTestRunner(stream=sys.stdout, verbosity=2))

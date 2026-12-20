import importlib.util
import os
import shutil
import ssl
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

SOURCE = Path(__file__).with_name("ensure-internal-tls.py")
SPEC = importlib.util.spec_from_file_location("internal_tls_round19", SOURCE)
TLS = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(TLS)
EXAMPLE = SOURCE.parent.parent / ".env.example"
OPS = SOURCE.parents[2] / "cli/edugrade_ops.py"
API_SETTINGS = """
EDUGRADE_INTERNAL_TLS_PORT=8443
EDUGRADE_INTERNAL_TLS_CERT_FILE=/run/secrets/api-tls/tls.crt
EDUGRADE_INTERNAL_TLS_KEY_FILE=/run/secrets/api-tls/tls.key
"""
# 只清除部署覆盖项，保留 OpenSSL 在 Windows 取得熵源和执行子进程所需的系统环境。
SYSTEM_ENV = {key: value for key, value in os.environ.items() if key.upper() in {"SYSTEMROOT", "WINDIR", "PATH", "TEMP", "TMP", "COMSPEC", "PATHEXT"}}


class InternalTlsTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.openssl = TLS.openssl_executable()
        cls.fixture = tempfile.TemporaryDirectory()
        cls.addClassCleanup(cls.fixture.cleanup)
        cls.fixture_root = Path(cls.fixture.name)
        cls.fixture_env = cls.fixture_root / ".env"
        cls.fixture_env.write_bytes(EXAMPLE.read_bytes())
        with patch.dict(os.environ, SYSTEM_ENV, clear=True):
            TLS.prepare_tls(cls.fixture_env, cls.fixture_root, cls.openssl, generate_local=True)
            cls.issue_gateway_certificates()

    @classmethod
    def issue_gateway_certificates(cls):
        # API 证书使用中间 CA。夹具可只替换叶证书，独立验证链和 SAN 的不同失败路径。
        certificates = cls.fixture_root / "certs"
        ca = certificates / "internal-ca/ca.crt"
        private = certificates / "private-ca"
        intermediate = private / "api-intermediate.crt"
        intermediate_key = private / "api-intermediate.key"
        gateway = certificates / "api-gateway"
        gateway.mkdir()
        key = gateway / "tls.key"
        extensions = private / "api-ext.cnf"
        names = (
            "subjectAltName=DNS:api-gateway,DNS:gateway.internal,IP:127.0.0.8,IP:2001:db8::10",
            "",
            "subjectAltName=DNS:api-gateway,DNS:127.0.0.8",
        )
        extensions.write_text(
            "[ca]\nbasicConstraints=critical,CA:TRUE,pathlen:0\nkeyUsage=critical,keyCertSign,cRLSign\nsubjectKeyIdentifier=hash\nauthorityKeyIdentifier=keyid\n"
            + "".join(
                f"[leaf{index}]\nbasicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\nextendedKeyUsage=serverAuth\n"
                f"subjectKeyIdentifier=hash\nauthorityKeyIdentifier=keyid\n{san}\n"
                for index, san in enumerate(names)
            ), encoding="ascii",
        )
        intermediate_csr = private / "api-intermediate.csr"
        gateway_csr = private / "api-gateway.csr"
        TLS.openssl_command(cls.openssl, "req", "-new", "-newkey", "rsa:2048", "-nodes",
                            "-config", private / "ca.cnf", "-subj", "/CN=EduGrade test intermediate",
                            "-keyout", intermediate_key, "-out", intermediate_csr)
        TLS.openssl_command(cls.openssl, "x509", "-req", "-in", intermediate_csr, "-CA", ca, "-CAkey", private / "ca.key",
                            "-set_serial", 10, "-days", 2, "-extfile", extensions, "-extensions", "ca", "-out", intermediate)
        TLS.openssl_command(cls.openssl, "req", "-new", "-newkey", "rsa:2048", "-nodes",
                            "-config", private / "ca.cnf", "-subj", "/CN=api-gateway", "-keyout", key, "-out", gateway_csr)
        leaf = private / "api-leaf.crt"
        for index, filename in enumerate(("tls.crt", "cn-only.crt", "ip-as-dns.crt")):
            TLS.openssl_command(cls.openssl, "x509", "-req", "-in", gateway_csr, "-CA", intermediate, "-CAkey", intermediate_key,
                                "-set_serial", 20 + index, "-days", 2, "-extfile", extensions, "-extensions", f"leaf{index}", "-out", leaf)
            (gateway / filename).write_bytes(leaf.read_bytes() + intermediate.read_bytes())
            if index == 0:
                (gateway / "leaf-only.crt").write_bytes(leaf.read_bytes())
        TLS.openssl_command(cls.openssl, "pkey", "-in", key, "-aes-256-cbc", "-passout", "pass:fixture",
                            "-out", gateway / "encrypted.key")
        shutil.copyfile(certificates / "grading-agent/server.key", gateway / "mismatched.key")
        untrusted = private / "api-untrusted.crt"
        TLS.openssl_command(cls.openssl, "x509", "-req", "-in", intermediate_csr, "-signkey", intermediate_key,
                            "-set_serial", 30, "-days", 2, "-extfile", extensions, "-extensions", "ca", "-out", untrusted)
        (gateway / "untrusted-chain.crt").write_bytes((gateway / "leaf-only.crt").read_bytes() + untrusted.read_bytes())

    def prepare_directory(self, directory, certificates=True):
        env = directory / ".env"
        env.write_bytes(EXAMPLE.read_bytes())
        if certificates:
            shutil.copytree(self.fixture_root / "certs", directory / "certs")
        return env

    def add_env(self, env, *lines):
        with env.open("a", encoding="utf-8") as stream:
            stream.write("\n" + "\n".join(lines) + "\n")

    def certificate_validity_days(self, directory):
        dates = TLS.openssl_command(self.openssl, "x509", "-in", directory / "certs/grading-agent/server.crt", "-dates", "-noout")
        times = {name: ssl.cert_time_to_seconds(value) for name, value in (line.split("=", 1) for line in dates.splitlines())}
        return (times["notAfter"] - times["notBefore"]) / 86400

    def test_fresh_default_local_generation_and_repeat_preserve_every_byte(self):
        with tempfile.TemporaryDirectory() as temporary, patch.dict(os.environ, SYSTEM_ENV, clear=True):
            directory = Path(temporary)
            env = self.prepare_directory(directory, certificates=False)
            TLS.prepare_tls(env, directory, self.openssl, generate_local=True)
            self.assertEqual(self.certificate_validity_days(directory), 2)
            before = {str(path.relative_to(directory)): path.read_bytes() for path in directory.rglob("*") if path.is_file()}
            TLS.prepare_tls(env, directory, self.openssl, generate_local=True)
            after = {str(path.relative_to(directory)): path.read_bytes() for path in directory.rglob("*") if path.is_file()}
            self.assertEqual(before, after)

    def test_missing_custom_production_or_partial_directories_never_generate(self):
        for change, partial in (("", True), (f"EDUGRADE_ENV=production\nEDUGRADE_INTERNAL_API_BASE_URL=https://api-gateway:8443\n{API_SETTINGS}", False),
                                ("EDUGRADE_INTERNAL_CA_DIR=./custom-ca", False)):
            with self.subTest(change=change, partial=partial), tempfile.TemporaryDirectory() as temporary, patch.dict(os.environ, SYSTEM_ENV, clear=True):
                directory = Path(temporary)
                env = self.prepare_directory(directory, certificates=False)
                if change:
                    env.write_text(env.read_text(encoding="utf-8") + "\n" + change + "\n", encoding="utf-8")
                if partial:
                    (directory / "certs").mkdir()
                    (directory / "certs" / "keep.key").write_text("existing key", encoding="utf-8")
                with self.assertRaisesRegex(ValueError, "preserved"):
                    TLS.prepare_tls(env, directory, self.openssl, generate_local=True)
                self.assertFalse((directory / "certs/internal-ca/ca.crt").exists())
                if partial:
                    self.assertEqual((directory / "certs/keep.key").read_text(), "existing key")

    def test_split_documents_validate_independent_dns_identity(self):
        with tempfile.TemporaryDirectory() as temporary, patch.dict(os.environ, SYSTEM_ENV, clear=True):
            directory = Path(temporary)
            env = self.prepare_directory(directory, certificates=False)
            self.add_env(env, "EDUGRADE_DOCUMENT_AI_SERVICE_URL=https://document-ai-service:8100")
            TLS.prepare_tls(env, directory, self.openssl, generate_local=True)
            self.assertTrue((directory / "certs/document-ai-service/server.crt").is_file())
            self.add_env(env, "EDUGRADE_DOCUMENT_AI_TLS_CERTS_DIR=./certs/grading-agent")
            with self.assertRaisesRegex(ValueError, "TLS validation failed for document-ai-service"):
                TLS.prepare_tls(env, directory, self.openssl)

    def test_key_mismatch_and_untrusted_ca_stop_validation(self):
        for fault in ("key", "ca"):
            with self.subTest(fault=fault), tempfile.TemporaryDirectory() as temporary, patch.dict(os.environ, SYSTEM_ENV, clear=True):
                directory = Path(temporary)
                env = self.prepare_directory(directory)
                target = directory / ("certs/grading-agent/server.key" if fault == "key" else "certs/internal-ca/ca.crt")
                target.chmod(0o600)
                replacement = directory / ("certs/math-verifier/server.key" if fault == "key" else "certs/grading-agent/server.crt")
                target.write_bytes(replacement.read_bytes())
                before = target.read_bytes()
                with self.assertRaises((ValueError, ssl.SSLError)):
                    TLS.prepare_tls(env, directory, self.openssl, generate_local=True)
                self.assertEqual(target.read_bytes(), before)

    def test_actual_hostname_http_and_escaping_paths_are_rejected(self):
        for change in ("EDUGRADE_AI_SERVICE_URL=https://wrong-host.invalid:8100", "EDUGRADE_GRADING_AGENT_HEALTH_URL=http://grading-agent:8100/health", "EDUGRADE_GRADING_AGENT_TLS_KEY_FILE=/run/secrets/grading-agent-tls/../private-ca/ca.key"):
            with self.subTest(change=change), tempfile.TemporaryDirectory() as temporary, patch.dict(os.environ, SYSTEM_ENV, clear=True):
                directory = Path(temporary)
                env = self.prepare_directory(directory)
                env.write_text(env.read_text(encoding="utf-8") + "\n" + change + "\n", encoding="utf-8")
                with self.assertRaises(ValueError):
                    TLS.prepare_tls(env, directory, self.openssl, generate_local=True)

    def test_expired_certificate_stops_without_rotation(self):
        with tempfile.TemporaryDirectory() as temporary, patch.dict(os.environ, SYSTEM_ENV, clear=True):
            directory = Path(temporary)
            env = self.prepare_directory(directory)
            cert = directory / "certs/grading-agent/server.crt"
            cert.chmod(0o600)
            # 用 CA 的明确起止日期签发过期证书，避免负 -days 在新版 OpenSSL 被拒绝。
            ca_root = directory / "certs/private-ca"
            (ca_root / "expired-index.txt").write_text("", encoding="ascii")
            (ca_root / "expired-serial").write_text("1000\n", encoding="ascii")
            config = ca_root / "expired.cnf"
            config.write_text(
                "[ca]\ndefault_ca=fixture\n[fixture]\n"
                + f"database={ca_root.as_posix()}/expired-index.txt\n"
                + f"serial={ca_root.as_posix()}/expired-serial\nnew_certs_dir={ca_root.as_posix()}\n"
                + f"certificate={(directory / 'certs/internal-ca/ca.crt').as_posix()}\n"
                + f"private_key={ca_root.as_posix()}/ca.key\ndefault_md=sha256\n"
                + "policy=fixture_policy\ncopy_extensions=copy\n[fixture_policy]\ncommonName=supplied\n",
                encoding="ascii",
            )
            subprocess.run([str(self.openssl), "ca", "-batch", "-config", str(config),
                            "-in", str(ca_root / "grading-agent.csr"), "-startdate", "20000101000000Z",
                            "-enddate", "20000102000000Z", "-out", str(cert)], check=True, capture_output=True)
            before = cert.read_bytes()
            with self.assertRaises(ValueError):
                TLS.prepare_tls(env, directory, self.openssl, generate_local=True)
            self.assertEqual(cert.read_bytes(), before)

    def test_compose_host_environment_overrides_are_validated(self):
        with patch.dict(os.environ, {**SYSTEM_ENV, "EDUGRADE_AI_SERVICE_URL": "https://wrong-host.invalid:8100"}, clear=True), self.assertRaisesRegex(ValueError, "TLS validation failed"):
            TLS.prepare_tls(self.fixture_env, self.fixture_root, self.openssl)

    def test_api_tls_accepts_served_chain_for_dns_ipv4_and_ipv6_sans(self):
        for endpoint in ("https://gateway.internal:8443", "https://127.0.0.8:8443", "https://[2001:db8::10]:8443", "http://api-gateway:8080"):
            with self.subTest(endpoint=endpoint), tempfile.TemporaryDirectory() as temporary, patch.dict(os.environ, SYSTEM_ENV, clear=True):
                directory = Path(temporary)
                env = self.prepare_directory(directory)
                self.add_env(env, API_SETTINGS, f"EDUGRADE_INTERNAL_API_BASE_URL={endpoint}")
                TLS.prepare_tls(env, directory, self.openssl)

    def test_api_tls_requires_listener_and_mount_paths_for_https(self):
        for change, expected in (
            ("EDUGRADE_INTERNAL_API_BASE_URL=https://api-gateway:8443", "configured together"),
            (API_SETTINGS + "EDUGRADE_INTERNAL_TLS_KEY_FILE=", "configured together"),
            (API_SETTINGS + "EDUGRADE_INTERNAL_TLS_CERT_FILE=/tmp/tls.crt", "inside its Compose mount"),
            ("EDUGRADE_ENV=production", "require HTTPS"),
        ):
            with self.subTest(change=change), tempfile.TemporaryDirectory() as temporary, patch.dict(os.environ, SYSTEM_ENV, clear=True):
                directory = Path(temporary)
                env = self.prepare_directory(directory, certificates=False)
                self.add_env(env, change)
                with self.assertRaisesRegex(ValueError, expected):
                    TLS.prepare_tls(env, directory, self.openssl, generate_local=True)
                self.assertFalse((directory / "certs").exists())

    def test_api_tls_rejects_wrong_names_missing_chain_and_invalid_keys(self):
        for change, endpoint, failure in (
            ("", "wrong.invalid", "Hostname mismatch"),
            ("", "127.0.0.9", "IP address mismatch"),
            ("EDUGRADE_INTERNAL_TLS_CERT_FILE=/run/secrets/api-tls/cn-only.crt", "api-gateway", "Hostname mismatch"),
            ("EDUGRADE_INTERNAL_TLS_CERT_FILE=/run/secrets/api-tls/ip-as-dns.crt", "127.0.0.8", "IP address mismatch"),
            ("EDUGRADE_INTERNAL_TLS_CERT_FILE=/run/secrets/api-tls/leaf-only.crt", "api-gateway", "unable to get local issuer certificate"),
            ("EDUGRADE_INTERNAL_TLS_CERT_FILE=/run/secrets/api-tls/untrusted-chain.crt", "api-gateway", "self-signed certificate in certificate chain"),
            ("EDUGRADE_INTERNAL_TLS_KEY_FILE=/run/secrets/api-tls/mismatched.key", "api-gateway", "KEY_VALUES_MISMATCH"),
            ("EDUGRADE_INTERNAL_TLS_KEY_FILE=/run/secrets/api-tls/encrypted.key", "api-gateway", "must be unencrypted"),
        ):
            with self.subTest(change=change, endpoint=endpoint), tempfile.TemporaryDirectory() as temporary, patch.dict(os.environ, SYSTEM_ENV, clear=True):
                directory = Path(temporary)
                env = self.prepare_directory(directory)
                self.add_env(env, API_SETTINGS, change, f"EDUGRADE_INTERNAL_API_BASE_URL=https://{endpoint}:8443")
                with self.assertRaisesRegex(ValueError, f"TLS validation failed for api-gateway.*{failure}"):
                    TLS.prepare_tls(env, directory, self.openssl)

    def test_existing_python_and_ops_cli_check_same_gateway_fixture(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = Path(temporary)
            env = self.prepare_directory(directory)
            self.add_env(env, API_SETTINGS, "EDUGRADE_INTERNAL_API_BASE_URL=https://gateway.internal:8443")
            arguments = ["--env-file", str(env), "--compose-directory", str(directory), "--openssl", str(self.openssl)]
            for cli in ((str(SOURCE),), (str(OPS), "tls")):
                with self.subTest(cli=cli):
                    result = subprocess.run([sys.executable, "-B", "-X", "utf8", *cli, *arguments], capture_output=True,
                                            encoding="utf-8", env=SYSTEM_ENV, check=True)
                    self.assertIn("api-gateway: certificate expires", result.stdout)
                    self.assertIn("hostnames verified", result.stdout)

    def run_windows_script(self, directory, script, *arguments):
        environment = {**SYSTEM_ENV, "PATH": str(directory) + os.pathsep + str(Path(sys.executable).parent), "EDUGRADE_TEST_OPENSSL": str(self.openssl)}
        powershell = Path(os.environ["SystemRoot"]) / "System32/WindowsPowerShell/v1.0/powershell.exe"
        return subprocess.run([str(powershell), "-NoProfile", "-ExecutionPolicy", "Bypass", "-File",
                               str(SOURCE.with_name(script)), *arguments], env=environment, encoding="oem",
                              capture_output=True, check=False)

    @unittest.skipUnless(os.name == "nt", "Windows PowerShell wrapper")
    def test_windows_wrapper_uses_shared_default_and_explicit_validity(self):
        for settings, days in (([], 2), (["-LocalValidDays", "3"], 3)):
            with self.subTest(days=days), tempfile.TemporaryDirectory() as temporary:
                directory = Path(temporary)
                env = self.prepare_directory(directory, certificates=False)
                result = self.run_windows_script(directory, "prepare-internal-tls.ps1", "-EnvFile", str(env),
                                                 "-ComposeDirectory", str(directory), *settings)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertEqual(self.certificate_validity_days(directory), days)

    @unittest.skipUnless(os.name == "nt", "Windows entrypoint ordering")
    def test_direct_init_stops_before_docker_on_invalid_gateway_tls(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = Path(temporary)
            env = self.prepare_directory(directory)
            self.add_env(env, API_SETTINGS, "EDUGRADE_INTERNAL_API_BASE_URL=https://wrong.invalid:8443")
            compose = directory / "docker-compose.yml"
            compose.write_text("services: {}\n", encoding="utf-8")
            (directory / "docker.cmd").write_text("@echo DOCKER_MUST_NOT_RUN\r\n@exit /b 81\r\n", encoding="ascii")
            result = self.run_windows_script(directory, "init.ps1", "-ComposeFile", str(compose),
                                             "-EnvFile", str(env))
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("Internal TLS preparation failed", result.stdout + result.stderr)
            self.assertIn("api-gateway (wrong.invalid)", result.stdout + result.stderr)
            self.assertNotIn("DOCKER_MUST_NOT_RUN", result.stdout + result.stderr)


if __name__ == "__main__":
    unittest.main()

import os
import ssl
import unittest
from dataclasses import replace
from unittest.mock import patch

from grading_agent.config import Settings
from grading_agent.grading_receipts import ReceiptConfig
from grading_agent.server import (
    GradingAgentHTTPServer,
    _tls_context,
    serve,
    serve_documents,
    serve_grading,
)
from helpers import settings


class ServerTLSTests(unittest.TestCase):
    def setUp(self):
        self.settings = Settings(
            service_token="test-service-token-with-at-least-32-characters",
            tls_cert_file="server.crt",
            tls_key_file="server.key",
        )

    @patch("grading_agent.server.ssl.SSLContext")
    def test_tls_factory_loads_chain_and_enforces_tls12_before_serving(self, context_type):
        config = self._listener_config(self.settings)
        self.assertIs(config.ssl_context_factory, _tls_context)
        self.assertIs(config.ssl_context_factory(config, None), context_type.return_value)
        context_type.assert_called_once_with(ssl.PROTOCOL_TLS_SERVER)
        context = context_type.return_value
        self.assertEqual(context.minimum_version, ssl.TLSVersion.TLSv1_2)
        context.load_cert_chain.assert_called_once_with("server.crt", "server.key")

    def _listener_config(self, config):
        # 只替换运行循环，核对交给真实 Uvicorn 的配置和监听资源的最终归属。
        fixture = settings()
        config = replace(config, host="127.0.0.1", port=0, contract_root=fixture.contract_root,
                         receipt_config=ReceiptConfig("redis", __file__, "1" * 64, b"k" * 32),
                         prompt_root=fixture.prompt_root)
        with patch("grading_agent.server.uvicorn.Server.run", autospec=True) as run:
            serve(config)
        run.assert_called_once()
        self.assertEqual(run.call_args.kwargs["sockets"][0].fileno(), -1)
        return run.call_args.args[0].config

    @patch("grading_agent.server.ssl.SSLContext")
    def test_invalid_certificate_never_returns_a_plaintext_context(self, context_type):
        config = self._listener_config(self.settings)
        context_type.return_value.load_cert_chain.side_effect = OSError("invalid certificate")
        with self.assertRaisesRegex(OSError, "invalid certificate"):
            config.ssl_context_factory(config, None)

    @patch("grading_agent.server.GradingAgentApplication")
    @patch("grading_agent.server.GradingAgentHTTPServer")
    def test_uvicorn_startup_failure_closes_listener(self, server_type, _app_type):
        server_type.return_value.serve_forever.side_effect = OSError("startup failed")
        with self.assertRaisesRegex(OSError, "startup failed"):
            serve(replace(self.settings, receipt_config=ReceiptConfig("redis", __file__, "1" * 64, b"k" * 32)))
        server_type.return_value.server_close.assert_called_once_with()

    def test_embedded_listener_checks_bound_address_before_socket_creation(self):
        with (
            patch("grading_agent.server.GradingAgentApplication") as application,
            patch("grading_agent.server.socket.create_server") as bind,
        ):
            application.settings = settings()
            with self.assertRaisesRegex(ValueError, "TLS certificate"):
                GradingAgentHTTPServer(("0.0.0.0", 0), application)
            bind.assert_not_called()

    def test_worker_count_is_bounded_for_environment_and_direct_settings(self):
        env = {
            "EDUGRADE_GRADING_AGENT_TOKEN": self.settings.service_token,
            "EDUGRADE_GRADING_AGENT_TLS_CERT_FILE": self.settings.tls_cert_file,
            "EDUGRADE_GRADING_AGENT_TLS_KEY_FILE": self.settings.tls_key_file,
        }
        with patch.dict(os.environ, env, clear=True):
            self.assertEqual(Settings.from_env().workers, 1)
            os.environ["EDUGRADE_GRADING_AGENT_WORKERS"] = "2"
            self.assertEqual(Settings.from_env().workers, 2)
            for count in ("0", "33", "1.5"):
                os.environ["EDUGRADE_GRADING_AGENT_WORKERS"] = count
                with self.assertRaisesRegex(ValueError, "WORKERS"):
                    Settings.from_env()
        for count in (True, "2", 0, 33):
            self.assert_rejected_before_application_or_bind(replace(self.settings, workers=count), "WORKERS")

    def test_multiple_grading_workers_require_shared_receipts_before_loading_or_binding(self):
        for start in (serve, serve_grading):
            with (
                self.subTest(entrypoint=start.__name__),
                patch("grading_agent.server.GradingAgentApplication") as application,
                patch("grading_agent.server.socket.create_server") as bind,
            ):
                with self.assertRaisesRegex(ValueError, "Redis"):
                    start(replace(self.settings, workers=2, environment="test"))
                application.assert_not_called()
                bind.assert_not_called()

    def test_single_production_worker_cannot_lose_receipts_after_restart(self):
        for start in (serve, serve_grading):
            for environment in ("production", "staging", "unknown", ""):
                with (
                    self.subTest(entrypoint=start.__name__, environment=environment),
                    patch("grading_agent.server.GradingAgentApplication") as application,
                    patch("grading_agent.server.socket.create_server") as bind,
                ):
                    with self.assertRaisesRegex(ValueError, "Redis"):
                        start(replace(self.settings, environment=environment))
                    application.assert_not_called()
                    bind.assert_not_called()

    def test_embedded_production_server_rejects_missing_receipts_before_binding(self):
        with patch("grading_agent.server.socket.create_server") as bind:
            application = type("Application", (), {"settings": self.settings})()
            with self.assertRaisesRegex(ValueError, "Redis"):
                GradingAgentHTTPServer(("127.0.0.1", 0), application)
            bind.assert_not_called()

    def test_invalid_receipt_object_never_reaches_a_listener(self):
        with patch("grading_agent.server.socket.create_server") as bind:
            with self.assertRaisesRegex(TypeError, "Redis"):
                serve(replace(self.settings, receipt_config=True))
            bind.assert_not_called()

    def test_document_workers_preflight_tls_and_hide_config_from_factory_repr(self):
        with (
            patch("grading_agent.server.socket.create_server") as bind,
            patch("grading_agent.server.Multiprocess") as supervisor,
        ):
            with self.assertRaises(FileNotFoundError):
                serve_documents(replace(self.settings, workers=2, tls_cert_file="__missing_server__.crt"))
            bind.assert_not_called()
            supervisor.assert_not_called()
            config = settings(workers=2)
            serve_documents(config)
            supervisor.return_value.run.assert_called_once_with()
            uvicorn_config = supervisor.call_args.args[0]
            self.assertEqual(uvicorn_config.workers, 2)
            self.assertTrue(uvicorn_config.factory)
            self.assertNotIn(config.service_token, repr(uvicorn_config.app))
            self.assertNotIn(config.model_api_key, repr(uvicorn_config.app))

    def assert_rejected_before_application_or_bind(self, settings, message="TLS certificate"):
        with (
            patch("grading_agent.server.GradingAgentApplication") as application_type,
            patch("grading_agent.server.GradingAgentHTTPServer") as server_type,
            patch("grading_agent.server.ssl.SSLContext") as context_type,
        ):
            with self.assertRaisesRegex(ValueError, message):
                serve(settings)
            application_type.assert_not_called()
            server_type.assert_not_called()
            context_type.assert_not_called()

    def test_dedicated_processes_reject_invalid_credentials_and_plaintext_before_binding(self):
        for start in (serve_grading, serve_documents):
            for invalid in (
                replace(self.settings, service_token=""),
                replace(self.settings, tls_cert_file="", tls_key_file=""),
            ):
                with (
                    self.subTest(entrypoint=start.__name__),
                    patch("grading_agent.server.GradingAgentApplication") as grading,
                    patch("grading_agent.server.build_provider_adapter") as provider,
                    patch("grading_agent.server.socket.create_server") as bind,
                ):
                    with self.assertRaises(ValueError):
                        start(invalid)
                    grading.assert_not_called()
                    provider.assert_not_called()
                    bind.assert_not_called()

    def test_direct_settings_rejects_plaintext_outside_explicit_development(self):
        for environment in ("production", "staging", "unknown", "", "testing"):
            for opt_in in (False, True):
                with self.subTest(environment=environment, opt_in=opt_in):
                    self.assert_rejected_before_application_or_bind(
                        replace(
                            self.settings, environment=environment, host="127.0.0.1",
                            tls_cert_file="", tls_key_file="", allow_insecure_loopback_http=opt_in,
                        )
                    )

    def test_direct_settings_rejects_development_plaintext_without_opt_in(self):
        for environment in ("local", "development", "dev", "test"):
            with self.subTest(environment=environment):
                self.assert_rejected_before_application_or_bind(
                    replace(
                        self.settings, environment=environment, host="127.0.0.1",
                        tls_cert_file="", tls_key_file="",
                    )
                )

    def test_direct_settings_rejects_non_boolean_opt_in(self):
        for opt_in in ("true", "false", "", 1, 0, None):
            for certificate_configured in (False, True):
                with self.subTest(opt_in=opt_in, certificate_configured=certificate_configured):
                    self.assert_rejected_before_application_or_bind(
                        replace(
                            self.settings, environment="test", host="127.0.0.1",
                            tls_cert_file="server.crt" if certificate_configured else "",
                            tls_key_file="server.key" if certificate_configured else "",
                            allow_insecure_loopback_http=opt_in,
                        ),
                        "must be a boolean",
                    )

    def test_direct_settings_rejects_wildcard_dns_remote_ipv6_and_invalid_hosts(self):
        for host in (
            "0.0.0.0", "192.0.2.1", "8.8.8.8", "localhost", "grading-agent",
            "127.1", "127.000.0.1", "127.0.0.1.example", "::1", "::ffff:127.0.0.1", "invalid",
        ):
            with self.subTest(host=host):
                self.assert_rejected_before_application_or_bind(
                    replace(
                        self.settings, environment="test", host=host, tls_cert_file="", tls_key_file="",
                        allow_insecure_loopback_http=True,
                    )
                )

    def test_direct_settings_rejects_empty_or_non_string_hosts(self):
        for host in ("", 2130706433, None):
            with self.subTest(host=host):
                self.assert_rejected_before_application_or_bind(
                    replace(
                        self.settings, environment="test", host=host, tls_cert_file="", tls_key_file="",
                        allow_insecure_loopback_http=True,
                    ),
                    "HOST",
                )

    def test_direct_settings_rejects_missing_or_whitespace_credentials_before_bind(self):
        for service_token in ("", "too-short", " " * 32, "test-service-token-with whitespace-characters"):
            with self.subTest(service_token=service_token):
                self.assert_rejected_before_application_or_bind(
                    replace(self.settings, service_token=service_token), "TOKEN"
                )

    def test_direct_partial_tls_cannot_fall_back_to_development_http(self):
        for tls_cert_file, tls_key_file in (("server.crt", ""), ("", "server.key")):
            with self.subTest(tls_cert_file=tls_cert_file, tls_key_file=tls_key_file):
                self.assert_rejected_before_application_or_bind(
                    replace(
                        self.settings, environment="dev", host="127.0.0.1",
                        tls_cert_file=tls_cert_file, tls_key_file=tls_key_file,
                        allow_insecure_loopback_http=True,
                    ),
                    "configured together",
                )

    def test_direct_explicit_development_loopback_http_skips_tls_and_closes(self):
        for environment in ("local", "development", "dev", "test"):
            for host in ("127.0.0.1", "127.1.2.3"):
                with (
                    self.subTest(environment=environment, host=host),
                    patch("grading_agent.server.GradingAgentApplication") as application_type,
                    patch("grading_agent.server.GradingAgentHTTPServer") as server_type,
                    patch("grading_agent.server.ssl.SSLContext") as context_type,
                ):
                    settings = replace(
                        self.settings, environment=environment, host=host,
                        tls_cert_file="", tls_key_file="", allow_insecure_loopback_http=True,
                    )
                    serve(settings)
                    application_type.assert_called_once_with(settings)
                    server_type.assert_called_once_with((host, settings.port), application_type.return_value)
                    context_type.assert_not_called()
                    server_type.return_value.serve_forever.assert_called_once_with()
                    server_type.return_value.server_close.assert_called_once_with()

    def test_configured_tls_takes_precedence_over_development_http_opt_in(self):
        config = self._listener_config(replace(self.settings, environment="dev", allow_insecure_loopback_http=True))
        self.assertIs(config.ssl_context_factory, _tls_context)
        self.assertEqual((config.ssl_certfile, config.ssl_keyfile), ("server.crt", "server.key"))

    def test_explicit_loopback_transport_disables_tls_and_framework_access_logs(self):
        config = self._listener_config(replace(
            self.settings, environment="dev", allow_insecure_loopback_http=True, tls_cert_file="", tls_key_file="",
        ))
        self.assertIsNone(config.ssl_context_factory)
        self.assertFalse(config.is_ssl)
        self.assertFalse(config.access_log)
        self.assertFalse(config.proxy_headers)

import os
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

from ocr_worker.config import load_settings

BASE_ENV = {
    "EDUGRADE_API_BASE_URL": "http://api-gateway:8080",
    "EDUGRADE_OCR_WORKER_TENANT_CODE": "demo",
    "EDUGRADE_OCR_WORKER_USERNAME": "ocr-worker",
    "EDUGRADE_OCR_WORKER_PASSWORD": "test-only",
}


class ConfigTests(unittest.TestCase):
    @patch.dict(os.environ, {**BASE_ENV, "EDUGRADE_OCR_WORKER_PASSWORD": ""}, clear=True)
    def test_password_and_math_token_load_from_files(self):
        with TemporaryDirectory() as temporary:
            password_file = Path(temporary) / "ocr-password"
            password_file.write_bytes(b"ocr-file-password\r\n")
            token_file = Path(temporary) / "math-token"
            token = "verifier-file-token" * 2
            token_file.write_text(token, encoding="utf-8")
            with patch.dict(os.environ, {
                "EDUGRADE_OCR_WORKER_PASSWORD_FILE": str(password_file),
                "EDUGRADE_MATH_VERIFY_TOKEN_FILE": str(token_file),
            }):
                settings = load_settings()

        self.assertEqual(settings.password, "ocr-file-password")
        self.assertEqual(settings.math_verify_token, token)

    @patch.dict(os.environ, BASE_ENV, clear=True)
    def test_ambiguous_password_sources_are_rejected_before_reading(self):
        with (
            patch.dict(os.environ, {"EDUGRADE_OCR_WORKER_PASSWORD_FILE": "unused-private-path"}),
            self.assertRaisesRegex(ValueError, "^set only one of EDUGRADE_OCR_WORKER_PASSWORD"),
        ):
            load_settings()

    @patch.dict(os.environ, {**BASE_ENV, "EDUGRADE_OCR_WORKER_PASSWORD": ""}, clear=True)
    def test_invalid_password_files_do_not_fall_back_or_disclose_the_path(self):
        with TemporaryDirectory() as temporary:
            password_file = Path(temporary) / "private-path"
            with patch.dict(os.environ, {"EDUGRADE_OCR_WORKER_PASSWORD_FILE": str(password_file)}):
                cases = (
                    (None, "could not read a UTF-8 secret"),
                    (b"\xff", "could not read a UTF-8 secret"),
                    (b"\r\n", "must contain one non-empty credential"),
                    (b"first\nsecond", "must contain one non-empty credential"),
                    (b"a" * 8193, "must contain one non-empty credential"),
                )
                for content, expected in cases:
                    with self.subTest(expected=expected):
                        if content is not None:
                            password_file.write_bytes(content)
                        with self.assertRaisesRegex(ValueError, expected) as failure:
                            load_settings()
                        self.assertNotIn(str(password_file), str(failure.exception))

    @patch.dict(os.environ, BASE_ENV, clear=True)
    def test_reliable_lease_defaults_are_valid(self):
        settings = load_settings()

        self.assertEqual(settings.batch_size, 1)
        self.assertEqual(settings.lease_seconds, 300)
        self.assertEqual(settings.worker_id, "ocr-worker")
        self.assertEqual(settings.heartbeat_interval, 10)
        self.assertEqual(settings.heartbeat_timeout, 3)
        self.assertTrue(settings.ocr_runtime_enabled)
        self.assertEqual(settings.cpu_threads, 4)
        self.assertEqual(settings.enable_mkldnn, "auto")
        self.assertTrue(settings.use_textline_orientation)
        self.assertEqual(settings.text_det_limit_side_len, 64)
        self.assertEqual(settings.text_recognition_batch_size, 1)
        self.assertIsNone(settings.formula_recognition_batch_size)
        self.assertEqual(settings.formula_result_cache_size, 2048)
        self.assertEqual(settings.formula_max_padding_height_ratio, 0.75)
        self.assertEqual(settings.formula_model_lifecycle, "auto")
        self.assertFalse(settings.formula_prewarm_fallback)
        self.assertEqual(settings.math_verify_base_url, "https://math-verification-worker:8092")

    @patch.dict(os.environ, {**BASE_ENV, "EDUGRADE_OCR_WORKER_ID": "scan", "EDUGRADE_WORKER_REPLICA_IDENTITY": "true"}, clear=True)
    @patch("edugrade_worker_runtime.identity.os.getpid", return_value=1)
    def test_compose_replicas_use_different_lease_owners(self, _getpid):
        with patch("edugrade_worker_runtime.identity.socket.gethostname", return_value="replica-a"):
            first = load_settings().worker_id
            self.assertEqual(load_settings().worker_id, first)
        with patch("edugrade_worker_runtime.identity.socket.gethostname", return_value="replica-b"):
            self.assertEqual(load_settings().worker_id, "scan-replica-b-1")
        self.assertEqual(first, "scan-replica-a-1")

    @patch.dict(
        os.environ,
        {
            **BASE_ENV,
            "EDUGRADE_ENV": "production",
            "EDUGRADE_API_BASE_URL": "https://api-gateway:8443",
            "EDUGRADE_MATH_RUNTIME_ENABLED": "true",
            "EDUGRADE_MATH_VERIFY_TOKEN": "synthetic-math-token-" + "x" * 32,
        },
        clear=True,
    )
    def test_math_runtime_default_verifier_url_is_https_in_production(self):
        settings = load_settings()

        self.assertTrue(settings.math_runtime_enabled)
        self.assertEqual(settings.math_verify_base_url, "https://math-verification-worker:8092")

    @patch.dict(
        os.environ,
        {
            **BASE_ENV,
            "EDUGRADE_ENV": "test",
            "EDUGRADE_MATH_RUNTIME_ENABLED": "true",
            "EDUGRADE_MATH_VERIFY_BASE_URL": "http://127.0.0.1:8092",
            "EDUGRADE_MATH_VERIFY_TOKEN": "synthetic-math-token-" + "x" * 32,
        },
        clear=True,
    )
    def test_explicit_development_verifier_url_keeps_loopback_override(self):
        settings = load_settings()

        self.assertEqual(settings.math_verify_base_url, "http://127.0.0.1:8092")

    @patch.dict(
        os.environ,
        {
            **BASE_ENV,
            "EDUGRADE_ENV": "production",
            "EDUGRADE_API_BASE_URL": "https://api-gateway:8443",
            "EDUGRADE_MATH_RUNTIME_ENABLED": "true",
            "EDUGRADE_MATH_VERIFY_BASE_URL": "http://math-verification-worker:8092",
            "EDUGRADE_MATH_VERIFY_TOKEN": "synthetic-math-token-" + "x" * 32,
        },
        clear=True,
    )
    def test_production_verifier_url_rejects_explicit_non_loopback_http(self):
        with self.assertRaisesRegex(ValueError, "MATH_VERIFY_BASE_URL"):
            load_settings()

    @patch.dict(
        os.environ,
        {
            **BASE_ENV,
            "EDUGRADE_FORMULA_MODEL_LIFECYCLE": "resident",
            "EDUGRADE_FORMULA_RECOGNITION_BATCH_SIZE": "8",
            "EDUGRADE_FORMULA_PREWARM_FALLBACK": "yes",
        },
        clear=True,
    )
    def test_formula_model_lifecycle_can_be_overridden(self):
        settings = load_settings()

        self.assertEqual(settings.formula_model_lifecycle, "resident")
        self.assertEqual(settings.formula_recognition_batch_size, 8)
        self.assertTrue(settings.formula_prewarm_fallback)

    @patch.dict(os.environ, {**BASE_ENV, "EDUGRADE_FORMULA_MODEL_LIFECYCLE": "sometimes"}, clear=True)
    def test_formula_lifecycle_must_be_supported(self):
        with self.assertRaisesRegex(ValueError, "MODEL_LIFECYCLE"):
            load_settings()

    @patch.dict(os.environ, {**BASE_ENV, "EDUGRADE_OCR_CPU_THREADS": "0"}, clear=True)
    def test_cpu_threads_are_bounded(self):
        with self.assertRaisesRegex(ValueError, "CPU_THREADS"):
            load_settings()

    @patch.dict(os.environ, {**BASE_ENV, "EDUGRADE_OCR_ENABLE_MKLDNN": "sometimes"}, clear=True)
    def test_mkldnn_mode_is_explicit(self):
        with self.assertRaisesRegex(ValueError, "MKLDNN"):
            load_settings()

    @patch.dict(os.environ, {**BASE_ENV, "EDUGRADE_OCR_TEXT_RECOGNITION_BATCH_SIZE": "0"}, clear=True)
    def test_recognition_batch_size_is_positive(self):
        with self.assertRaisesRegex(ValueError, "RECOGNITION_BATCH_SIZE"):
            load_settings()

    @patch.dict(os.environ, {**BASE_ENV, "EDUGRADE_OCR_BATCH_SIZE": "2"}, clear=True)
    def test_batch_size_greater_than_one_fails_before_claim(self):
        with self.assertRaisesRegex(ValueError, "must be 1"):
            load_settings()

    @patch.dict(
        os.environ,
        {
            **BASE_ENV,
            "EDUGRADE_OCR_LEASE_SECONDS": "30",
            "EDUGRADE_OCR_HEARTBEAT_INTERVAL": "28",
            "EDUGRADE_OCR_HEARTBEAT_TIMEOUT": "3",
        },
        clear=True,
    )
    def test_heartbeat_timeout_must_finish_before_lease_expires(self):
        with self.assertRaisesRegex(ValueError, "interval plus timeout"):
            load_settings()

    @patch.dict(os.environ, {**BASE_ENV, "EDUGRADE_OCR_MIN_CONFIDENCE": "NaN"}, clear=True)
    def test_non_finite_confidence_is_rejected(self):
        with self.assertRaisesRegex(ValueError, "MIN_CONFIDENCE"):
            load_settings()

    @patch.dict(os.environ, {**BASE_ENV, "EDUGRADE_OCR_POLL_INTERVAL": "-1"}, clear=True)
    def test_non_positive_poll_interval_is_rejected(self):
        with self.assertRaisesRegex(ValueError, "POLL_INTERVAL"):
            load_settings()

    @patch.dict(os.environ, {**BASE_ENV, "EDUGRADE_FORMULA_MAX_PADDING_HEIGHT_RATIO": "5"}, clear=True)
    def test_formula_padding_height_ratio_is_bounded(self):
        with self.assertRaisesRegex(ValueError, "MAX_PADDING_HEIGHT_RATIO"):
            load_settings()

    @patch.dict(
        os.environ,
        {**BASE_ENV, "EDUGRADE_OCR_RUNTIME_ENABLED": "false", "EDUGRADE_MATH_RUNTIME_ENABLED": "false"},
        clear=True,
    )
    def test_at_least_one_runtime_must_be_enabled(self):
        with self.assertRaisesRegex(ValueError, "at least one"):
            load_settings()


if __name__ == "__main__":
    unittest.main()

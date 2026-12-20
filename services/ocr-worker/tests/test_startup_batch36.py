from __future__ import annotations

import os
import signal
import unittest
from contextlib import ExitStack
from dataclasses import replace
from unittest.mock import Mock, patch

from edugrade_worker_runtime import TaskLeaseContext
from edugrade_worker_runtime.gateway import SessionRefreshError
from ocr_worker import __main__ as worker_main
from ocr_worker.config import Settings, load_settings

BASE_ENV = {
    "EDUGRADE_API_BASE_URL": "http://api-gateway:8080",
    "EDUGRADE_OCR_WORKER_TENANT_CODE": "demo",
    "EDUGRADE_OCR_WORKER_USERNAME": "ocr-worker",
    "EDUGRADE_OCR_WORKER_PASSWORD": "test-only",
}


def worker_settings(**overrides):
    return replace(
        Settings(
            api_base_url=BASE_ENV["EDUGRADE_API_BASE_URL"],
            tenant_code="demo",
            username="ocr-worker",
            password="test-only",
            formula_deployment_profile_path="D:/tools/test-formula-profile.json",
        ),
        **overrides,
    )


class StartupConfigBatch36Tests(unittest.TestCase):
    def test_first_error_keeps_validation_order_across_groups(self):
        # 同时设置多个错误，保护提取职责后仍保留的首次失败优先顺序。
        cases = [
            ({"EDUGRADE_API_BASE_URL": "invalid", "EDUGRADE_OCR_WORKER_TENANT_CODE": ""}, "API_BASE_URL"),
            ({"EDUGRADE_OCR_WORKER_TENANT_CODE": "", "EDUGRADE_OCR_MIN_CONFIDENCE": "NaN"}, "TENANT_CODE"),
            ({"EDUGRADE_OCR_WORKER_USERNAME": "", "EDUGRADE_OCR_WORKER_PASSWORD": ""}, "USERNAME"),
            ({"EDUGRADE_OCR_PREPROCESS_PROFILE": " ", "EDUGRADE_OCR_MIN_CONFIDENCE": "NaN"}, "PREPROCESS_PROFILE"),
            ({"EDUGRADE_OCR_MIN_CONFIDENCE": "NaN", "EDUGRADE_OCR_POLL_INTERVAL": "-1"}, "MIN_CONFIDENCE"),
            ({"EDUGRADE_OCR_POLL_INTERVAL": "-1", "EDUGRADE_OCR_BATCH_SIZE": "2"}, "POLL_INTERVAL"),
            ({"EDUGRADE_OCR_BATCH_SIZE": "2", "EDUGRADE_FORMULA_RECOGNITION_BATCH_SIZE": "0"}, "OCR_BATCH_SIZE"),
            ({"EDUGRADE_FORMULA_RECOGNITION_BATCH_SIZE": "0", "EDUGRADE_FORMULA_RESULT_CACHE_SIZE": "-1"}, "FORMULA_RECOGNITION_BATCH_SIZE"),
            ({"EDUGRADE_FORMULA_MAX_PADDING_HEIGHT_RATIO": "inf", "EDUGRADE_OCR_LEASE_SECONDS": "1"}, "MAX_PADDING_HEIGHT_RATIO"),
            ({"EDUGRADE_FORMULA_DEPLOYMENT_PROFILE_PATH": " ", "EDUGRADE_OCR_LEASE_SECONDS": "1"}, "DEPLOYMENT_PROFILE_PATH"),
            ({"EDUGRADE_OCR_LEASE_SECONDS": "1", "EDUGRADE_OCR_RUNTIME_ENABLED": "false"}, "lease_seconds"),
            ({"EDUGRADE_OCR_RUNTIME_ENABLED": "false"}, "at least one"),
        ]
        for overrides, first_error in cases:
            with (
                self.subTest(first_error=first_error),
                patch.dict(os.environ, {**BASE_ENV, **overrides}, clear=True),
                self.assertRaisesRegex(ValueError, first_error),
            ):
                load_settings()

    def test_math_validation_precedes_governed_paper_model_pair(self):
        math_env = {
            **BASE_ENV,
            "EDUGRADE_MATH_RUNTIME_ENABLED": "true",
            "EDUGRADE_PAPER_FORMULA_RUNTIME_ENABLED": "true",
        }
        cases = [
            ({"EDUGRADE_MATH_VERIFY_BASE_URL": "invalid", "EDUGRADE_FORMULA_MODEL_VERSION": "unknown"}, "MATH_VERIFY_BASE_URL"),
            ({"EDUGRADE_FORMULA_MODEL_VERSION": "unknown"}, "MATH_VERIFY_TOKEN"),
            ({"EDUGRADE_MATH_VERIFY_TOKEN": "t" * 32, "EDUGRADE_FORMULA_MODEL_VERSION": "unknown"}, "FORMULA_MODEL_VERSION"),
            ({"EDUGRADE_MATH_VERIFY_TOKEN": "t" * 32, "EDUGRADE_FORMULA_MODEL_VERSION": "PP-FormulaNet_plus-L"}, "governed plus-M then plus-L"),
        ]
        for overrides, first_error in cases:
            with (
                self.subTest(first_error=first_error),
                patch.dict(os.environ, {**math_env, **overrides}, clear=True),
                self.assertRaisesRegex(ValueError, first_error),
            ):
                load_settings()

    def test_numeric_bounds_and_non_finite_values_keep_original_contract(self):
        bounded_fields = {
            "EDUGRADE_OCR_MIN_CONFIDENCE": ("0", "1"),
            "EDUGRADE_OCR_CPU_THREADS": ("1", "64"),
            "EDUGRADE_OCR_TEXT_DET_LIMIT_SIDE_LEN": ("32", "4096"),
            "EDUGRADE_OCR_TEXT_RECOGNITION_BATCH_SIZE": ("1", "64"),
            "EDUGRADE_FORMULA_RECOGNITION_BATCH_SIZE": ("1", "16"),
            "EDUGRADE_FORMULA_RESULT_CACHE_SIZE": ("0", "100000"),
            "EDUGRADE_FORMULA_MAX_PADDING_PIXELS": ("12", "512"),
            "EDUGRADE_FORMULA_MAX_PADDING_HEIGHT_RATIO": ("0.25", "2"),
            "EDUGRADE_FORMULA_RENDER_SIMILARITY_THRESHOLD": ("0", "1"),
        }
        for boundary in (0, 1):
            overrides = {name: limits[boundary] for name, limits in bounded_fields.items()}
            with self.subTest(boundary=boundary), patch.dict(os.environ, {**BASE_ENV, **overrides}, clear=True):
                settings = load_settings()
                self.assertEqual(settings.formula_recognition_batch_size, (1, 16)[boundary])
                self.assertEqual(settings.formula_result_cache_size, (0, 100000)[boundary])
        for name in (
            "EDUGRADE_OCR_MIN_CONFIDENCE",
            "EDUGRADE_OCR_POLL_INTERVAL",
            "EDUGRADE_FORMULA_MAX_PADDING_HEIGHT_RATIO",
            "EDUGRADE_FORMULA_RENDER_SIMILARITY_THRESHOLD",
        ):
            for value in ("NaN", "inf", "-inf"):
                with (
                    self.subTest(name=name, value=value),
                    patch.dict(os.environ, {**BASE_ENV, name: value}, clear=True),
                    self.assertRaisesRegex(ValueError, name),
                ):
                    load_settings()


class WorkerMainBatch36Tests(unittest.TestCase):
    def setUp(self):
        # 所有模型和运行器都使用替身；只验证正式 main 的启动、退避和退出边界。
        self.stack = ExitStack()
        self.addCleanup(self.stack.close)
        self.settings = worker_settings()
        self.events = []
        self.log = Mock()
        self.client = Mock(token=None)
        self.client.login.side_effect = self._login
        self.ocr = Mock()
        self.math = Mock()
        self.symbolic = Mock()
        self.paper = Mock()
        self.ocr.process_once.side_effect = self._processing("ocr:process", [KeyboardInterrupt()])
        self.math.process_once.side_effect = self._processing("math:process", [0])
        self.symbolic.process_once.side_effect = self._processing("symbolic:process", [0])
        self.paper.process_once.side_effect = self._processing("paper:process", [0])
        self._patch("load_settings", side_effect=lambda: self.settings)
        self._patch("EduGradeClient", side_effect=lambda **_: self._record("client:constructed", self.client))
        self.ocr_factory = self._patch("OCRRunner", side_effect=lambda **_: self._record("ocr-runner:constructed", self.ocr))
        self.math_factory = self._patch("MathUnderstandingRunner", side_effect=lambda **_: self._record("math-runner:constructed", self.math))
        self.symbolic_factory = self._patch("SymbolicVerificationRunner", side_effect=lambda **_: self._record("symbolic-runner:constructed", self.symbolic))
        self.paper_factory = self._patch("PaperFormulaRunner", side_effect=lambda **_: self._record("paper-runner:constructed", self.paper))
        self.vision_factory = self._patch("VisionRecognition", side_effect=lambda *_: Mock())
        self.router_factory = self._patch("RecognitionRouter", return_value=Mock())
        self.verifier_factory = self._patch("MathVerificationClient", return_value=Mock())
        self.validator_factory = self._patch("FormulaValidator", return_value=Mock())
        self.stack.enter_context(patch.object(worker_main.logging, "getLogger", return_value=self.log))
        self.stack.enter_context(patch.object(worker_main.logging, "basicConfig"))
        self.sleep = self.stack.enter_context(patch.object(worker_main.WorkerLoopRunner, "wait", side_effect=KeyboardInterrupt))
        self.stack.enter_context(patch("edugrade_worker_runtime.loop.random.uniform", side_effect=lambda start, _: start))

    def _patch(self, name, **kwargs):
        return self.stack.enter_context(patch.object(worker_main, name, **kwargs))

    def _record(self, event, result):
        self.events.append(event)
        return result

    def _login(self):
        self.events.append("login")
        self.client.token = "authenticated"

    def _processing(self, event, outcomes):
        steps = iter(outcomes)

        def process():
            self.events.append(event)
            outcome = next(steps)
            if isinstance(outcome, BaseException):
                raise outcome
            return outcome

        return process

    def _enable_math(self):
        self.settings = replace(self.settings, math_runtime_enabled=True, math_verify_token="t" * 32)

    def _enable_paper(self):
        self.settings = replace(self.settings, paper_formula_runtime_enabled=True)

    def test_vision_adapter_is_created_from_each_task_lease(self):
        self._enable_math()
        self._enable_paper()
        with self.assertRaises(KeyboardInterrupt):
            worker_main.main()
        self.vision_factory.assert_not_called()
        lease = TaskLeaseContext("task-1", "lease-1", "ocr-worker", "worker-1")
        text_factory = self.ocr_factory.call_args.kwargs["engine_for_task"]
        paper_factory = self.paper_factory.call_args.kwargs["vision_for_task"]
        math_factory = self.math_factory.call_args.kwargs["router_for_task"]
        self.assertIs(text_factory, paper_factory)
        self.assertIsNot(text_factory(lease), text_factory(lease))
        math_factory(lease)
        self.vision_factory.assert_called_with(self.client, lease)
        args = self.router_factory.call_args.kwargs
        self.assertIs(args["text_engine"], args["formula_engine"])
        self.assertIs(args["text_engine"], args["formula_detector"])

    def test_math_only_runs_recognition_then_symbolic_verification(self):
        self._enable_math()
        self.settings = replace(self.settings, ocr_runtime_enabled=False)
        self.symbolic.process_once.side_effect = self._processing("symbolic:process", [KeyboardInterrupt()])
        with self.assertRaises(KeyboardInterrupt):
            worker_main.main()
        self.ocr_factory.assert_not_called()
        self.assertEqual(self.events[-2:], ["math:process", "symbolic:process"])

    def test_paper_formula_polls_after_work_then_empty_queue(self):
        self._enable_paper()
        self.settings = replace(self.settings, ocr_runtime_enabled=False, formula_model_lifecycle="per_job")
        self.paper.process_once.side_effect = self._processing("paper:process", [2, 0, KeyboardInterrupt()])
        self.sleep.side_effect = None
        with self.assertRaises(KeyboardInterrupt):
            worker_main.main()
        self.assertEqual(self.paper.process_once.call_count, 3)
        self.sleep.assert_called_once_with(self.settings.poll_interval)
        args = self.paper_factory.call_args.kwargs
        self.assertEqual(args["runtime_plan"], {"runtime_mode": "model_api"})
        self.assertNotIn("fallback", args)

    def test_four_queues_keep_poll_order(self):
        self._enable_math()
        self._enable_paper()
        self.ocr.process_once.side_effect = self._processing("ocr:process", [1, 1, KeyboardInterrupt()])
        self.math.process_once.side_effect = self._processing("math:process", [0, 0])
        self.symbolic.process_once.side_effect = self._processing("symbolic:process", [0, 0])
        self.paper.process_once.side_effect = self._processing("paper:process", [1, 0])
        with self.assertRaises(KeyboardInterrupt):
            worker_main.main()
        calls = [event for event in self.events if event.endswith(":process")]
        self.assertEqual(calls, ["ocr:process", "math:process", "symbolic:process", "paper:process"] * 2 + ["ocr:process"])
        self.sleep.assert_not_called()

    def test_sigterm_during_ocr_finishes_the_task_and_skips_other_queues(self):
        self._enable_math()
        self._enable_paper()

        def complete_after_signal():
            self.events.append("ocr:claim")
            signal.raise_signal(signal.SIGTERM)
            self.events.append("ocr:complete")
            return 1

        self.ocr.process_once.side_effect = complete_after_signal
        worker_main.main()

        self.assertEqual(self.events[-2:], ["ocr:claim", "ocr:complete"])
        self.ocr.process_once.assert_called_once_with()
        self.math.process_once.assert_not_called()
        self.symbolic.process_once.assert_not_called()
        self.paper.process_once.assert_not_called()
        self.sleep.assert_not_called()

    def test_authentication_error_clears_token_before_next_login(self):
        self.client.token = "expired"
        self.ocr.process_once.side_effect = self._processing("ocr:process", [worker_main.AuthenticationError("expired"), KeyboardInterrupt()])
        self.sleep.side_effect = None
        observed_tokens = []

        def login():
            observed_tokens.append(self.client.token)
            self._login()

        self.client.login.side_effect = login
        with self.assertRaises(KeyboardInterrupt):
            worker_main.main()
        self.assertEqual(observed_tokens, [None])
        self.assertEqual(self.client.token, "authenticated")
        self.sleep.assert_called_once_with(self.settings.poll_interval)
        self.log.warning.assert_called_once_with("worker authentication expired; login will be retried")

    def test_late_session_rejection_preserves_the_token_held_by_the_poll_loop(self):
        self.client.token = "newer"
        failure = worker_main.AuthenticationError("session_refresh_rejected", status_code=401)
        failure.__cause__ = SessionRefreshError("session_refresh_rejected", status_code=401)
        self.ocr.process_once.side_effect = self._processing("ocr:process", [failure, KeyboardInterrupt()])
        self.sleep.side_effect = None

        with self.assertRaises(KeyboardInterrupt):
            worker_main.main()

        self.assertEqual(self.client.token, "newer")
        self.client.login.assert_not_called()
        self.log.warning.assert_called_once_with("worker request authentication failed; polling will continue")

    def test_api_error_retries_without_resetting_existing_token(self):
        self.client.token = "existing"
        self.ocr.process_once.side_effect = self._processing("ocr:process", [worker_main.APIError("request failed"), KeyboardInterrupt()])
        self.sleep.side_effect = None
        with self.assertRaises(KeyboardInterrupt):
            worker_main.main()
        self.client.login.assert_not_called()
        self.assertEqual(self.client.token, "existing")
        self.sleep.assert_called_once_with(self.settings.poll_interval)
        self.log.warning.assert_called_once_with("worker API request failed; polling will continue", extra={"error_type": "APIError"})

    def test_unexpected_error_retries_and_keyboard_interrupt_still_escapes(self):
        self.ocr.process_once.side_effect = self._processing("ocr:process", [RuntimeError("unexpected"), KeyboardInterrupt()])
        self.sleep.side_effect = None
        with self.assertRaises(KeyboardInterrupt):
            worker_main.main()
        self.client.login.assert_called_once_with()
        self.sleep.assert_called_once_with(self.settings.poll_interval)
        self.log.exception.assert_called_once_with("unexpected OCR worker error; polling will continue")


if __name__ == "__main__":
    unittest.main()


from __future__ import annotations

import logging
from collections.abc import Callable

from edugrade_worker_runtime import (
    TaskLeaseContext,
    WorkerLoopRunner,
    configure_json_logging,
)
from edugrade_worker_runtime.gateway import SessionRefreshError

from .api import APIError, AuthenticationError, EduGradeClient
from .config import Settings, load_settings
from .formula_validation import FormulaValidator
from .math_runner import MathUnderstandingRunner, MathVerificationClient
from .paper_formula import PaperFormulaRunner
from .recognition_router import RecognitionRouter
from .runner import OCRRunner, WorkerConfig
from .symbolic_runner import SymbolicVerificationRunner
from .vision_api import VisionRecognition


def _build_worker_config(settings: Settings) -> WorkerConfig:
    return WorkerConfig(
        worker_id=settings.worker_id,
        batch_size=settings.batch_size,
        engine=settings.engine,
        engine_version=settings.engine_version,
        preprocess_profile=settings.preprocess_profile,
        lease_seconds=settings.lease_seconds,
        heartbeat_interval=settings.heartbeat_interval,
        heartbeat_timeout=settings.heartbeat_timeout,
        cpu_threads=getattr(settings, "cpu_threads", 4),
        enable_mkldnn=getattr(settings, "enable_mkldnn", "auto"),
        enable_hpi=getattr(settings, "enable_hpi", False),
        use_textline_orientation=getattr(settings, "use_textline_orientation", True),
        text_det_limit_type=getattr(settings, "text_det_limit_type", "min"),
        text_det_limit_side_len=getattr(settings, "text_det_limit_side_len", 64),
        text_recognition_batch_size=getattr(settings, "text_recognition_batch_size", 1),
    )


def _build_math_runners(
    settings: Settings,
    client: EduGradeClient,
    vision_for_task: Callable[[TaskLeaseContext], VisionRecognition],
    worker_config: WorkerConfig,
) -> tuple[MathUnderstandingRunner | None, SymbolicVerificationRunner | None]:
    if not settings.math_runtime_enabled:
        return None, None

    def router_for_task(lease: TaskLeaseContext) -> RecognitionRouter:
        vision = vision_for_task(lease)
        return RecognitionRouter(
            text_engine=vision,
            formula_engine=vision,
            formula_detector=vision,
            formula_batch_size=settings.formula_recognition_batch_size or 1,
            formula_max_padding=settings.formula_max_padding_pixels,
            formula_max_padding_height_ratio=settings.formula_max_padding_height_ratio,
        )

    verifier = MathVerificationClient(settings.math_verify_base_url, settings.math_verify_token)
    return (
        MathUnderstandingRunner(api=client, router_for_task=router_for_task, verifier=verifier, config=worker_config),
        SymbolicVerificationRunner(api=client, verifier=verifier, config=worker_config),
    )


def _build_paper_formula_runner(
    settings: Settings,
    client: EduGradeClient,
    vision_for_task: Callable[[TaskLeaseContext], VisionRecognition],
    worker_config: WorkerConfig,
) -> PaperFormulaRunner | None:
    if not settings.paper_formula_runtime_enabled:
        return None
    return PaperFormulaRunner(
        api=client,
        config=worker_config,
        vision_for_task=vision_for_task,
        max_padding=settings.formula_max_padding_pixels,
        max_padding_height_ratio=settings.formula_max_padding_height_ratio,
        batch_size=settings.formula_recognition_batch_size or 1,
        runtime_plan={"runtime_mode": "model_api"},
        validator=FormulaValidator(render_similarity_threshold=settings.formula_render_similarity_threshold),
    )


def _poll_runners(
    loop: WorkerLoopRunner,
    client: EduGradeClient,
    runner: OCRRunner | None,
    math_runners: tuple[MathUnderstandingRunner | None, SymbolicVerificationRunner | None],
    paper_formula_runner: PaperFormulaRunner | None,
    log: logging.Logger,
) -> None:
    def cycle() -> int:
        if client.token is None:
            client.login()
            log.info("worker authenticated")
        processed = 0
        # 各处理器独立领取任务。收到退出信号后，已领取任务可提交结果，后续队列停止领取。
        for current_runner in (runner, *math_runners, paper_formula_runner):
            if loop.stopping:
                break
            if current_runner is not None:
                processed += current_runner.process_once()
        return processed

    def on_error(exc: Exception) -> None:
        if isinstance(exc, AuthenticationError):
            # 刷新逻辑已按被拒令牌更新会话，轮询层不能清除其他请求取得的新令牌。
            if not isinstance(exc.__cause__, SessionRefreshError):
                client.token = None
            if client.token is None:
                log.warning("worker authentication expired; login will be retried")
            else:
                log.warning("worker request authentication failed; polling will continue")
        elif isinstance(exc, APIError):
            log.warning("worker API request failed; polling will continue", extra={"error_type": type(exc).__name__})
        else:
            log.exception("unexpected OCR worker error; polling will continue")

    loop.run(cycle, on_error=on_error)


def main() -> None:
    settings = load_settings()
    configure_json_logging(settings.worker_id)
    log = logging.getLogger("edugrade.ocr_worker")
    with WorkerLoopRunner.handling_signals(settings.poll_interval) as loop:
        if loop.stopping:
            return
        client = EduGradeClient(
            base_url=settings.api_base_url,
            tenant_code=settings.tenant_code,
            username=settings.username,
            password=settings.password,
        )

        def vision_for_task(lease: TaskLeaseContext) -> VisionRecognition:
            return VisionRecognition(client, lease)

        worker_config = _build_worker_config(settings)
        runner = (
            OCRRunner(api=client, engine_for_task=vision_for_task, config=worker_config)
            if settings.ocr_runtime_enabled else None
        )
        math_runners = _build_math_runners(settings, client, vision_for_task, worker_config)
        paper_formula_runner = _build_paper_formula_runner(settings, client, vision_for_task, worker_config)
        _poll_runners(loop, client, runner, math_runners, paper_formula_runner, log)


if __name__ == "__main__":
    main()

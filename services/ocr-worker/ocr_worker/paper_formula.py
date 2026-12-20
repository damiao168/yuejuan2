from __future__ import annotations

# Runner 持有任务身份、心跳与唯一终态；裁片、推理和结果投影分别在独立阶段中执行。
import time
from collections.abc import Callable
from typing import Any

from edugrade_worker_runtime import TaskLeaseContext

from .api import APIError, AuthenticationError
from .formula_validation import FormulaValidationResult, FormulaValidator
from .math_layout import (
    FORMULA_DETECTOR_ACCEPT_SCORE,
    FORMULA_EDGE_INK_THRESHOLD,
    FormulaLayoutDetector,
    _adaptive_crop_formula,
)
from .math_layout import open_image as _open_image
from .paper_formula_crops import FormulaCropStage
from .paper_formula_inference import (
    FormulaInferenceStage,
    _bucketed_batches,
    _recognize_many,
)

# 保留旧模块的纯 helper 入口，现有消费者无需因职责拆分改变导入路径。
from .paper_formula_projection import (
    FORMULA_VALIDATION_VERSION,
    _candidate,
    _needs_fallback,
    _progress,
    _select_formula,
    _select_formula_candidate,
    _select_validated,
    _valid_formula,
    formula_region,
)
from .recognition_router import FormulaEngine
from .runner import WorkerConfig, _api_retryable, _LeaseHeartbeat, _task_lease
from .vision_api import VisionRecognition

__all__ = [
    "FORMULA_VALIDATION_VERSION",
    "PaperFormulaRunner",
    "_bucketed_batches",
    "_candidate",
    "_needs_fallback",
    "_recognize_many",
    "_select_formula",
    "_select_formula_candidate",
    "_select_validated",
    "_valid_formula",
]


class PaperFormulaRunner:
    def __init__(
        self,
        *,
        api: Any,
        config: WorkerConfig,
        detector: FormulaLayoutDetector | None = None,
        primary: FormulaEngine | None = None,
        fallback: FormulaEngine | None = None,
        vision_for_task: Callable[[TaskLeaseContext], VisionRecognition] | None = None,
        padding: int = 12,
        max_padding: int = 96,
        max_padding_height_ratio: float = 0.75,
        batch_size: int = 4,
        validator: FormulaValidator | None = None,
        runtime_plan: dict[str, Any] | None = None,
    ) -> None:
        # 启动入口按租约注入 API 识别器；显式适配器供独立验证各阶段。
        if vision_for_task is None and (detector is None or primary is None):
            raise ValueError("configure formula detection and recognition or a task factory")
        self.api, self.config, self.detector = api, config, detector
        self.primary, self.fallback, self.padding = primary, fallback, padding
        self.max_padding = max(max_padding, padding)
        self.max_padding_height_ratio = max(0.25, max_padding_height_ratio)
        self.batch_size = max(1, batch_size)
        self.validator = validator or FormulaValidator()
        self.runtime_plan = dict(runtime_plan or {})
        self.vision_for_task = vision_for_task

    def process_once(self) -> int:
        tasks = self.api.claim_paper_formula_tasks(self.config.worker_id, self.config.lease_seconds)
        for task in tasks:
            self._process(task)
        return len(tasks)

    def _process(self, task: dict[str, Any]) -> None:
        started = time.monotonic()
        import_id = str(task["source_id"])
        # 保留领取任务的元数据契约检查；此字段不能用于选择 HTTP 请求租户。
        if "tenant_id" not in task:
            raise KeyError("tenant_id")
        lease = _task_lease(task, self.config.worker_id)
        payload = task.get("payload") or {}
        policy = payload.get("recognition_policy") or {}
        pages = payload.get("pages")
        if payload.get("subject_code") != "mathematics" or not policy.get("formula_enabled") or not isinstance(pages, list):
            self.api.fail_paper_import(import_id, lease, "invalid_formula_route", False)
            return
        vision = self.vision_for_task(lease) if self.vision_for_task is not None else None
        detector, primary = (vision, vision) if vision is not None else (self.detector, self.primary)
        assert detector is not None and primary is not None
        with _LeaseHeartbeat(
            api=self.api,
            lease=lease,
            interval=self.config.heartbeat_interval,
            lease_seconds=self.config.lease_seconds,
            request_timeout=self.config.heartbeat_timeout,
        ) as heartbeat:
            regions: list[dict[str, Any]] = []
            try:
                page_total = len(pages)
                detector_accept_score = float(policy.get("accept_detector_score", FORMULA_DETECTOR_ACCEPT_SCORE))
                edge_threshold = float(policy.get("max_edge_ink_ratio", FORMULA_EDGE_INK_THRESHOLD))
                formula_batch_size = max(1, int(policy.get("formula_batch_size", self.batch_size)))
                max_padding = max(self.padding, int(policy.get("max_roi_padding_pixels", self.max_padding)))
                render_threshold = float(policy.get("render_similarity_threshold", self.validator.render_similarity_threshold))
                crops = self._detect_formula_crops(
                    pages, policy, lease, heartbeat, max_padding, edge_threshold, page_total, detector,
                )
                roi_total = len(crops)
                # 先完成所有主识别并校验。API 路径上的疑难区域进入复核，不会请求其他模型。
                eligible, primary_results, primary_validations, fallback_indices = self._recognize_primary_crops(
                    crops, heartbeat, formula_batch_size, detector_accept_score, render_threshold, roi_total, primary,
                )
                fallback_results: dict[int, Any] = {}
                fallback_validations: dict[int, FormulaValidationResult] = {}
                if self.fallback is not None and vision is None:
                    fallback_results, fallback_validations = self._recognize_fallback_crops(
                        crops, fallback_indices, heartbeat, formula_batch_size, detector_accept_score, render_threshold,
                    )
                for item_index, item in enumerate(crops):
                    region = self._formula_region(
                        item_index, item, primary_results, primary_validations,
                        fallback_results, fallback_validations, detector_accept_score, detector.model_version,
                    )
                    if vision is not None:
                        region["detector_engine"] = vision.engine_name
                    regions.append(region)

                heartbeat.set_progress(
                    _progress(
                        "formula_recognition",
                        "completed",
                        roi_total,
                        roi_total,
                        "formula_region",
                        primary.model_version,
                        f"公式识别完成，识别 {len(eligible)} 个，复核 {sum(region['status'] != 'accepted' for region in regions)} 个",
                        batch_size=formula_batch_size,
                        **self.runtime_plan,
                    ),
                    flush=True,
                )
            except AuthenticationError:
                raise
            except Exception as exc:  # noqa: BLE001 - 捕获模型等后端异常，先停止心跳再上报任务失败。
                heartbeat.stop()
                self.api.fail_paper_import(
                    import_id,
                    lease,
                    f"paper_formula_failed:{type(exc).__name__}"[:80],
                    not isinstance(exc, APIError) or _api_retryable(exc),
                    error_detail={"error_type": type(exc).__name__, "message": str(exc)[:500]},
                    duration_ms=int((time.monotonic() - started) * 1000),
                )
                return
            # 停止心跳失败仍沿原路径抛出，不能继续写入成功终态。
            heartbeat.stop()
            self.api.complete_paper_import_formula(
                import_id,
                lease,
                {
                    "duration_ms": int((time.monotonic() - started) * 1000),
                    "regions": regions,
                },
            )

    def _detect_formula_crops(
        self,
        pages: list[dict[str, Any]],
        policy: dict[str, Any],
        lease: TaskLeaseContext,
        heartbeat: _LeaseHeartbeat,
        max_padding: int,
        edge_threshold: float,
        page_total: int,
        detector: Any,
    ) -> list[dict[str, Any]]:
        stage = FormulaCropStage(self.api, detector, self.padding, self.max_padding_height_ratio, self.runtime_plan)
        return stage.detect_formula_crops(
            pages, policy, lease, heartbeat, max_padding, edge_threshold, page_total,
            open_image=_open_image, adaptive_crop=_adaptive_crop_formula,
        )

    def _recognize_primary_crops(
        self,
        crops: list[dict[str, Any]],
        heartbeat: _LeaseHeartbeat,
        formula_batch_size: int,
        detector_accept_score: float,
        render_threshold: float,
        roi_total: int,
        primary: Any,
    ) -> tuple[list[int], dict[int, Any], dict[int, FormulaValidationResult], list[int]]:
        stage = FormulaInferenceStage(primary, self.fallback, self.validator, self.runtime_plan)
        return stage.recognize_primary_crops(
            crops, heartbeat, formula_batch_size, detector_accept_score, render_threshold, roi_total,
            recognize_many=_recognize_many,
        )

    def _recognize_fallback_crops(
        self,
        crops: list[dict[str, Any]],
        fallback_indices: list[int],
        heartbeat: _LeaseHeartbeat,
        formula_batch_size: int,
        detector_accept_score: float,
        render_threshold: float,
    ) -> tuple[dict[int, Any], dict[int, FormulaValidationResult]]:
        stage = FormulaInferenceStage(self.primary, self.fallback, self.validator, self.runtime_plan)
        return stage.recognize_fallback_crops(
            crops, fallback_indices, heartbeat, formula_batch_size, detector_accept_score, render_threshold,
            recognize_many=_recognize_many,
        )

    def _formula_region(
        self,
        item_index: int,
        item: dict[str, Any],
        primary_results: dict[int, Any],
        primary_validations: dict[int, FormulaValidationResult],
        fallback_results: dict[int, Any],
        fallback_validations: dict[int, FormulaValidationResult],
        detector_accept_score: float,
        detector_model: str,
    ) -> dict[str, Any]:
        return formula_region(
            detector_model, item_index, item, primary_results, primary_validations,
            fallback_results, fallback_validations, detector_accept_score,
        )

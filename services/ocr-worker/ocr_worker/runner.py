from __future__ import annotations

import hashlib
import io
import logging
import math
import threading
import time
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import UTC, datetime
from typing import Any

from edugrade_worker_runtime import (
    LeaseHeartbeat,
    TaskLeaseContext,
    validate_lease_timing,
)
from edugrade_worker_runtime.images import open_safe_image

from .api import WORKER_SERVICE, APIError, AuthenticationError
from .engine import VISION_ENGINE, VISION_PROTOCOL_VERSION, InvalidOCRImage, OCREngine

log = logging.getLogger(__name__)


def _task_lease(task: dict[str, Any], worker_id: str) -> TaskLeaseContext:
    task_id = str(task.get("id") or "").strip()
    lease_token = str(task.get("lease_token") or "").strip()
    worker_id = worker_id.strip()
    if not task_id or not lease_token or not worker_id:
        raise APIError("OCR task is missing its task capability")
    # 心跳与业务请求共用本次认领的身份，后续认领不会覆盖它。
    return TaskLeaseContext(task_id, lease_token, WORKER_SERVICE, worker_id, trace_id=task.get("trace_id"))


@dataclass(frozen=True)
class WorkerConfig:
    worker_id: str
    batch_size: int = 1
    engine: str = "paddleocr"
    engine_version: str = "pp-ocrv5"
    config_hash: str = ""
    preprocess_profile: str = "default"
    lease_seconds: int = 300
    heartbeat_interval: float = 10.0
    heartbeat_timeout: float = 3.0
    cpu_threads: int = 4
    enable_mkldnn: str = "auto"
    enable_hpi: bool = False
    use_textline_orientation: bool = True
    text_det_limit_type: str = "min"
    text_det_limit_side_len: int = 64
    text_recognition_batch_size: int = 1

    def __post_init__(self) -> None:
        # 轮询只处理一个任务，续约和完成使用同一次领取的租约。
        if self.batch_size != 1:
            raise ValueError("the sequential OCR worker must claim exactly one task")
        if not self.engine or not self.engine_version:
            raise ValueError("engine and engine_version must be configured")
        if self.cpu_threads < 1 or self.cpu_threads > 64:
            raise ValueError("cpu_threads must be between 1 and 64")
        validate_lease_timing(self.lease_seconds, self.heartbeat_interval, self.heartbeat_timeout)


@dataclass
class _OCRTaskResult:
    image_hash: Any = field(default_factory=hashlib.sha256)
    results: list[dict[str, Any]] = field(default_factory=list)
    download_ms: int = 0
    decode_ms: int = 0
    ocr_ms: int = 0
    region_count: int = 0


class _OCRProcessingError(Exception):
    def __init__(self, code: str, retryable: bool) -> None:
        super().__init__(code)
        self.code = code
        self.retryable = retryable


class OCRRunner:
    def __init__(
        self, *, api: Any, config: WorkerConfig, engine: OCREngine | None = None,
        engine_for_task: Callable[[TaskLeaseContext], OCREngine] | None = None,
    ) -> None:
        if (engine is None) == (engine_for_task is None):
            raise ValueError("configure exactly one OCR engine or task factory")
        self.api = api
        self.engine = engine
        self.engine_for_task = engine_for_task
        self.config = config

    def process_once(self) -> int:
        tasks = self.api.claim_tasks(self.config.worker_id, self.config.batch_size, self.config.lease_seconds)
        processed = 0
        for task in tasks:
            self._process_task(task)
            processed += 1
        return processed

    def _process_task(self, runtime_task: dict[str, Any]) -> None:
        start = time.monotonic()
        task_id = str(runtime_task["source_id"])
        # 保留领取任务的元数据契约检查；此字段不能用于选择 HTTP 请求租户。
        if "tenant_id" not in runtime_task:
            raise KeyError("tenant_id")
        lease = _task_lease(runtime_task, self.config.worker_id)
        engine = self.engine_for_task(lease) if self.engine_for_task is not None else self.engine
        assert engine is not None
        if str(runtime_task.get("source_type") or "") == "paper_import_job":
            self._process_paper_import(runtime_task, lease, start, engine)
            return
        incompatibility = self._runtime_incompatibility(runtime_task)
        if incompatibility is not None:
            self.api.fail_task(task_id, lease, incompatibility, False)
            return
        with _LeaseHeartbeat(
            api=self.api,
            lease=lease,
            interval=self.config.heartbeat_interval,
            lease_seconds=self.config.lease_seconds,
            request_timeout=self.config.heartbeat_timeout,
        ) as heartbeat:
            self.api.start_task(task_id, lease)
            task_input = self.api.get_task_input(task_id, lease)
            result = _OCRTaskResult()
            try:
                for page in task_input.get("pages", []):
                    heartbeat.raise_if_failed()
                    self._process_ocr_page(page, lease, result, engine)
            except _OCRProcessingError as exc:
                # 只转换下载、区域和引擎的已知失败；失租或停止失败必须先于终态写入抛出。
                heartbeat.stop()
                self.api.fail_task(task_id, lease, exc.code, exc.retryable)
                return
            heartbeat.raise_if_failed()
            if not result.results:
                heartbeat.stop()
                self.api.fail_task(task_id, lease, "empty_ocr_result", False)
                return
            duration_ms = int((time.monotonic() - start) * 1000)
            payload = {
                "worker_id": lease.worker_id,
                "model_version": engine.model_version,
                "config_hash": self._config_hash(engine),
                "input_hash": result.image_hash.hexdigest(),
                "duration_ms": duration_ms,
                "preprocess_profile": self.config.preprocess_profile,
                "results": result.results,
            }
            heartbeat.stop()
            log.info(
                "ocr task completed",
                extra={
                    "worker_id": self.config.worker_id,
                    "task_id": task_id,
                    "trace_id": lease.trace_id,
                    "page_count": len(task_input.get("pages", [])),
                    "region_count": result.region_count,
                    "model_version": engine.model_version,
                    "config_hash": payload["config_hash"],
                    "duration_ms": duration_ms,
                    "download_duration_ms": result.download_ms,
                    "decode_duration_ms": result.decode_ms,
                    "ocr_duration_ms": result.ocr_ms,
                    "result_block_count": len(result.results),
                },
            )
            self.api.complete_task(task_id, lease, payload)

    def _process_ocr_page(
        self, page: dict[str, Any], lease: TaskLeaseContext, result: _OCRTaskResult, engine: OCREngine,
    ) -> None:
        page_id = str(page["id"])
        download_start = time.monotonic()
        try:
            image_bytes = self.api.download(str(page["download_url"]), lease)
        except AuthenticationError:
            raise
        except APIError as exc:
            raise _OCRProcessingError("download_failed", True) from exc
        result.download_ms += int((time.monotonic() - download_start) * 1000)
        # 按页顺序累计原图；多个区域共用一次下载，重复页也仍计入输入身份。
        result.image_hash.update(image_bytes)
        regions = page.get("regions")
        if regions is not None and not isinstance(regions, list):
            raise _OCRProcessingError("invalid_ocr_region", False)
        page_regions = regions if isinstance(regions, list) and regions else [None]
        decoded_page = None
        if isinstance(regions, list) and regions:
            result.region_count += len(regions)
            decode_start = time.monotonic()
            try:
                decoded_page = _decode_region_page(image_bytes)
            except ValueError as exc:
                raise _OCRProcessingError("invalid_ocr_region", False) from exc
            result.decode_ms += int((time.monotonic() - decode_start) * 1000)
        try:
            for region in page_regions:
                self._process_ocr_region(page_id, image_bytes, decoded_page, region, result, engine)
        finally:
            if decoded_page is not None:
                decoded_page.close()

    def _process_ocr_region(
        self,
        page_id: str,
        image_bytes: bytes,
        decoded_page: Any,
        region: Any,
        result: _OCRTaskResult,
        engine: OCREngine,
    ) -> None:
        input_bytes = image_bytes
        offset = (0.0, 0.0)
        if region is not None:
            if not isinstance(region, dict):
                raise _OCRProcessingError("invalid_ocr_region", False)
            decode_start = time.monotonic()
            try:
                input_bytes, offset = _crop_region(decoded_page, region.get("bbox"))
            except (ValueError, TypeError) as exc:
                raise _OCRProcessingError("invalid_ocr_region", False) from exc
            result.decode_ms += int((time.monotonic() - decode_start) * 1000)
        ocr_start = time.monotonic()
        try:
            recognize_region = getattr(engine, "recognize_region", None)
            blocks = recognize_region(input_bytes) if region is not None and callable(recognize_region) else engine.recognize(input_bytes)
        except AuthenticationError:
            raise
        except InvalidOCRImage as exc:
            raise _OCRProcessingError("invalid_ocr_image", False) from exc
        except APIError as exc:
            raise _OCRProcessingError("ocr_engine_failed", _api_retryable(exc)) from exc
        except Exception as exc:
            raise _OCRProcessingError("ocr_engine_failed", True) from exc
        result.ocr_ms += int((time.monotonic() - ocr_start) * 1000)
        # 遍历和结果属性错误不属于引擎调用失败，保留原来的异常传播边界。
        _append_ocr_blocks(result, page_id, blocks, region, offset)

    def _process_paper_import(
        self, runtime_task: dict[str, Any], lease: TaskLeaseContext, start: float, engine: OCREngine,
    ) -> None:
        import_id = str(runtime_task["source_id"])
        payload = runtime_task.get("payload") or {}
        incompatibility = self._runtime_incompatibility(runtime_task)
        if incompatibility is not None:
            self.api.fail_paper_import(import_id, lease, incompatibility, False)
            return
        pages = payload.get("pages")
        if not isinstance(pages, list) or not pages:
            self.api.fail_paper_import(import_id, lease, "invalid_paper_ocr_payload", False)
            return
        with _LeaseHeartbeat(
            api=self.api, lease=lease, interval=self.config.heartbeat_interval,
            lease_seconds=self.config.lease_seconds, request_timeout=self.config.heartbeat_timeout,
        ) as heartbeat:
            try:
                blocks = self._recognize_paper_pages(pages, lease, heartbeat, engine)
            except AuthenticationError:
                raise
            except _OCRProcessingError as exc:
                heartbeat.stop()
                self.api.fail_paper_import(import_id, lease, exc.code, exc.retryable)
                return
            except Exception:  # noqa: BLE001 - OCR 后端可能抛出不同类型的错误。
                heartbeat.stop()
                # 未分类错误保守终止，并仅发送固定错误码，避免把模型/源文档内容写入失败记录。
                self.api.fail_paper_import(import_id, lease, "paper_ocr_failed", False)
                return
            # 完成请求保持在识别的 try 之外，提交失败不能再次报告为 OCR 失败。
            heartbeat.stop()
            duration_ms = int((time.monotonic() - start) * 1000)
            log.info(
                "paper import OCR task completed",
                extra={
                    "worker_id": self.config.worker_id,
                    "task_id": import_id,
                    "trace_id": lease.trace_id,
                    "page_count": len(pages),
                    "region_count": 0,
                    "model_version": engine.model_version,
                    "config_hash": self._config_hash(engine),
                    "duration_ms": duration_ms,
                    "download_duration_ms": None,
                    "decode_duration_ms": None,
                    "ocr_duration_ms": None,
                    "result_block_count": len(blocks),
                },
            )
            self.api.complete_paper_import_ocr(import_id, lease, {
                "duration_ms": duration_ms, "blocks": blocks,
            })

    def _recognize_paper_pages(
        self, pages: list[dict[str, Any]], lease: TaskLeaseContext, heartbeat: _LeaseHeartbeat, engine: OCREngine,
    ) -> list[dict[str, Any]]:
        blocks: list[dict[str, Any]] = []
        page_total = len(pages)
        heartbeat.set_progress({"stage": "text_ocr", "phase": "recognizing", "completed": 0, "total": page_total, "unit": "page", "page_total": page_total, "model": engine.model_version, "message": "正在识别第 1 页"}, flush=True)
        for page_index, page in enumerate(pages, 1):
            heartbeat.raise_if_failed()
            heartbeat.set_progress({"stage": "text_ocr", "phase": "recognizing", "completed": page_index - 1, "total": page_total, "unit": "page", "page_no": page_index, "page_total": page_total, "model": engine.model_version, "message": f"正在识别第 {page_index}/{page_total} 页"}, flush=True)
            source_id = str(page.get("source_id") or "")
            document_index = int(page.get("document_index", -1))
            page_no = int(page.get("page_no") or 0)
            if not source_id or document_index < 0 or page_no <= 0:
                raise _OCRProcessingError("invalid_paper_ocr_page", False)
            image = self._download_paper_page(page, lease)
            try:
                recognized = list(engine.recognize(image))
            except AuthenticationError:
                raise
            except APIError as exc:
                raise _OCRProcessingError("paper_ocr_engine_failed", _api_retryable(exc)) from exc
            except (TypeError, ValueError) as exc:
                raise _OCRProcessingError("invalid_paper_ocr_image", False) from exc
            except Exception as exc:
                # 各 OCR 引擎使用不同异常类型，统一转为可重试的引擎故障。
                raise _OCRProcessingError("paper_ocr_engine_failed", True) from exc
            for block in recognized:
                if _valid_block(block.text, block.bbox, block.confidence):
                    # 编号跨页累计，不能因 source 或 page 切换而重新从 1 开始。
                    blocks.append({"source_id": source_id, "document_index": document_index, "page_no": page_no, "block_id": f"{source_id}:{page_no}:{len(blocks)+1}", "text": block.text, "bbox": block.bbox, "confidence": block.confidence})
            heartbeat.set_progress({"stage": "text_ocr", "phase": "recognizing", "completed": page_index, "total": page_total, "unit": "page", "page_no": page_index, "page_total": page_total, "model": engine.model_version, "message": f"已识别 {page_index}/{page_total} 页，累计 {len(blocks)} 个文本块"}, flush=True)
        if not blocks:
            raise ValueError("empty_ocr_result")
        return blocks

    def _download_paper_page(self, page: dict[str, Any], lease: TaskLeaseContext) -> bytes:
        url = page.get("download_url")
        if not isinstance(url, str) or not url:
            raise _OCRProcessingError("invalid_paper_ocr_page", False)
        try:
            return self.api.download(url, lease)
        except AuthenticationError:
            raise
        except APIError as exc:
            # 仅传输、限流和暂时服务故障交回任务重试策略；无效输入、禁止重定向及其他 4xx 不重试。
            raise _OCRProcessingError("paper_ocr_download_failed", _api_retryable(exc)) from exc

    def _config_hash(self, engine: OCREngine) -> str:
        if self.config.config_hash:
            return self.config.config_hash
        model_revision = getattr(engine, "model_revision", "")
        if model_revision:
            raw = f"engine={engine.device}|model={engine.model_version}|revision={model_revision}|preprocess_profile={self.config.preprocess_profile}"
            return hashlib.sha256(raw.encode()).hexdigest()
        raw = (
            f"engine={self.config.engine}|engine_version={self.config.engine_version}|model_version={engine.model_version}|"
            f"device={engine.device}|preprocess_profile={self.config.preprocess_profile}|"
            f"cpu_threads={self.config.cpu_threads}|effective_mkldnn={getattr(engine, 'effective_mkldnn', self.config.enable_mkldnn == 'true')}|"
            f"enable_hpi={self.config.enable_hpi}|use_textline_orientation={self.config.use_textline_orientation}|"
            f"text_det_limit_type={self.config.text_det_limit_type}|text_det_limit_side_len={self.config.text_det_limit_side_len}|"
            f"text_recognition_batch_size={self.config.text_recognition_batch_size}|roi_text_det_limit_type=min|roi_text_det_limit_side_len=64"
        ).encode()
        return hashlib.sha256(raw).hexdigest()

    def _runtime_incompatibility(self, runtime_task: dict[str, Any]) -> str | None:
        payload = runtime_task.get("payload")
        if not isinstance(payload, dict):
            return "invalid_ocr_runtime_payload"
        engine = payload.get("engine")
        engine_version = payload.get("engine_version")
        if not isinstance(engine, str) or not engine.strip():
            return "invalid_ocr_runtime_payload"
        if not isinstance(engine_version, str) or not engine_version.strip():
            return "invalid_ocr_runtime_payload"
        if self.engine_for_task is not None and (
            (engine, engine_version) in {(VISION_ENGINE, VISION_PROTOCOL_VERSION), ("paddleocr", "pp-ocrv5")}
        ):
            # 已入队的 Paddle 标记只是旧协议值。租约绑定的执行器仍只调用模型 API。
            return None
        if engine != self.config.engine:
            return "unsupported_ocr_engine"
        if engine_version != self.config.engine_version:
            return "unsupported_ocr_engine_version"
        return None


def _api_retryable(exc: APIError) -> bool:
    if exc.retryable is not None:
        return exc.retryable
    return exc.status_code is None or exc.status_code in {408, 409, 425, 429, 500, 502, 503, 504}


def _append_ocr_blocks(result: _OCRTaskResult, page_id: str, blocks: Any, region: Any, offset: tuple[float, float]) -> None:
    for block in blocks:
        if not _valid_block(block.text, block.bbox, block.confidence):
            continue
        bbox = list(block.bbox)
        if region is not None:
            # 用实际取整后的裁剪偏移还原整页像素坐标，保留证据定位一致性。
            bbox[0] += offset[0]
            bbox[1] += offset[1]
        result.results.append(
            {
                "submission_page_id": page_id,
                "text": block.text,
                "bbox": bbox,
                "confidence": block.confidence,
            }
        )


class _LeaseHeartbeat(LeaseHeartbeat):
    def __init__(
        self,
        *,
        api: Any,
        lease: TaskLeaseContext,
        interval: float,
        lease_seconds: int,
        request_timeout: float,
    ) -> None:
        self.api = api
        self.lease = lease
        self._progress: dict[str, Any] = {}
        self._progress_event_seq = 0
        self._progress_lock = threading.Lock()
        super().__init__(
            send=self._send,
            interval=interval,
            lease_seconds=lease_seconds,
            request_timeout=request_timeout,
            thread_name=f"ocr-heartbeat-{lease.worker_id}",
        )

    def _send(self) -> None:
        with self._progress_lock:
            progress = dict(self._progress)
        self.api.heartbeat_task(
            self.lease,
            self.lease_seconds,
            self.request_timeout,
            progress=progress,
        )

    def set_progress(self, progress: dict[str, Any], *, flush: bool = False) -> None:
        with self._progress_lock:
            self._progress_event_seq += 1
            self._progress = {
                **progress,
                "event_seq": self._progress_event_seq,
                "progress_changed_at": datetime.now(UTC).isoformat(),
            }
        # 锁只保护快照和序号；网络发送在锁外，避免慢心跳阻塞进度更新。
        if flush:
            self._send()


def _valid_block(text: str, bbox: list[float], confidence: float) -> bool:
    if not text.strip() or len(bbox) != 4 or not math.isfinite(confidence) or confidence < 0 or confidence > 1:
        return False
    if not all(math.isfinite(value) for value in bbox):
        return False
    return bbox[0] >= 0 and bbox[1] >= 0 and bbox[2] > 0 and bbox[3] > 0


def _decode_region_page(image_bytes: bytes) -> Any:
    """按原尺寸解码一次，整页分区共用同一份 RGB 像素坐标。"""
    try:
        with open_safe_image(image_bytes) as source:
            return source.convert("RGB")
    except ImportError as exc:
        raise ValueError("Pillow is required for ROI OCR") from exc
    except Exception as exc:
        raise ValueError("page decode failed") from exc


def _crop_region(source: Any, bbox: object) -> tuple[bytes, tuple[float, float]]:
    """Crop one answer_segment and return its actual integer page offset.

    Regions are deliberately validated strictly. A malformed segment fails the task
    instead of silently changing answer/evidence coordinates.
    """
    if not isinstance(bbox, (list, tuple)) or len(bbox) != 4:
        raise ValueError("bbox must be [x,y,w,h]")
    values = [float(value) for value in bbox]
    if not all(math.isfinite(value) for value in values):
        raise ValueError("bbox must be finite")
    x, y, width, height = values
    if x < 0 or y < 0 or width <= 0 or height <= 0:
        raise ValueError("bbox dimensions are invalid")
    image_width, image_height = source.size
    if x + width > image_width or y + height > image_height:
        raise ValueError("bbox exceeds page bounds")
    # 向外取整，保留分段小数边界覆盖的所有像素。
    left, top = math.floor(x), math.floor(y)
    right, bottom = math.ceil(x + width), math.ceil(y + height)
    with source.crop((left, top, right, bottom)) as crop:
        output = io.BytesIO()
        crop.save(output, format="PNG")
        return output.getvalue(), (float(left), float(top))

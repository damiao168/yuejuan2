import copy
import hashlib
import json
import threading
import time
from collections import OrderedDict

from .app_v2 import ProductionMathV2Application
from .capabilities import CapabilityMatrix
from .contract import normalize_model_output, validate_request
from .errors import AgentError
from .execution_diagnostics import (
    attach_failure,
    merge_attempt_diagnostics,
    repairable_model_error,
    terminal_execution_error,
)
from .grading_receipts import open_receipts
from .grading_schemas import load_schemas
from .guardrails import detect_prompt_injection
from .model import PromptRegistry, sum_model_usage
from .model_runtime import ModelRuntime
from .provider_adapter import build_provider_adapter


class GradingAgentApplication(ModelRuntime):
    def __init__(self, settings, matrix=None, model=None, clock=None, logger=None, adapter_registry=None):
        self.matrix = matrix or CapabilityMatrix.load(settings.contract_root)
        if self.matrix.profile_id != settings.capability_profile:
            raise ValueError("configured capability profile does not match the governed capability matrix")
        super().__init__(settings, model or build_provider_adapter(settings, adapter_registry))
        self.prompt_registry = PromptRegistry(settings.prompt_root, settings.prompt_version)
        self.schemas = load_schemas(settings.contract_root)
        self.clock = clock or time.time
        self.logger = logger or self._default_logger
        self._cache = OrderedDict()
        self._cache_lock = threading.Lock()
        self._inflight = {}
        from .image_protocol import ImageGradingApplication
        self.receipts = open_receipts(settings)
        self.image_v3 = ImageGradingApplication(settings, self.model, receipts=self.receipts)
        self.math_v2 = ProductionMathV2Application(settings, self.model, clock=self.clock, logger=self.logger, receipts=self.receipts)

    def _dependencies_ready(self):
        return self.receipts is None or self.receipts.ready()

    def grade_v2(self, payload, idempotency_key, *, body_size, content_encoding=""):
        return self.math_v2.grade(payload, idempotency_key, body_size=body_size, content_encoding=content_encoding)

    def grade(self, payload, idempotency_key):
        request = copy.deepcopy(payload)
        validate_request(request, schemas=self.schemas)
        request_id = request["request_id"]
        self._validate_governed_request(request, idempotency_key)

        local_guard = detect_prompt_injection(request["answer_text"])
        if local_guard["detected"]:
            request["prompt_guard"]["suspected_injection"] = True
            request["prompt_guard"]["signals"] = list(
                dict.fromkeys(request["prompt_guard"]["signals"] + local_guard["signals"])
            )
        route = self.matrix.route(
            request["grade_level"], request["subject"], request["question_type"], request_id
        )
        digest = hashlib.sha256(
            json.dumps(request, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode("utf-8")
        ).hexdigest()

        if self.receipts is not None:
            timeout = self.settings.model_queue_timeout_seconds + self.settings.model_timeout_seconds * (self.settings.model_max_retries + 1) + 5
            result, replayed = self.receipts.run("v1", request_id, digest, timeout, lambda: self._grade_uncached(request, route))
            if replayed:
                self._log(request_id, "replayed", attempts=result["telemetry"]["attempts"])
            return result, replayed

        owner = False
        with self._cache_lock:
            self._purge_cache()
            existing = self._cache.get(idempotency_key)
            if existing:
                if existing[1] != digest:
                    raise AgentError(
                        "idempotency_conflict",
                        "idempotency key was already used for a different request",
                        status=409,
                        request_id=request_id,
                    )
                self._cache.move_to_end(idempotency_key)
                if isinstance(existing[2], AgentError):
                    raise existing[2].copy(request_id)
                self._log(request_id, "replayed", attempts=existing[2]["telemetry"]["attempts"])
                return copy.deepcopy(existing[2]), True
            inflight = self._inflight.get(idempotency_key)
            if inflight:
                if inflight["digest"] != digest:
                    raise AgentError(
                        "idempotency_conflict",
                        "idempotency key is in flight for a different request",
                        status=409,
                        request_id=request_id,
                    )
            else:
                inflight = {
                    "digest": digest,
                    "event": threading.Event(),
                    "result": None,
                    "error": None,
                }
                self._inflight[idempotency_key] = inflight
                owner = True

        # 同键同内容只由首个请求执行推理；等待者共享结果或错误，不能再次消耗模型额度。
        if not owner:
            return self._wait_for_inflight(inflight, request_id), True

        try:
            suggestion = self._grade_uncached(request, route)
        except AgentError as exc:
            with self._cache_lock:
                if terminal_execution_error(exc):
                    # 终态失败与成功共用进程内 TTL/LRU；同键重放不能重开一轮收费推理。
                    self._cache[idempotency_key] = (self.clock(), digest, exc.copy())
                    while len(self._cache) > self.settings.idempotency_max_entries:
                        self._cache.popitem(last=False)
                inflight["error"] = exc
                inflight["event"].set()
                self._inflight.pop(idempotency_key, None)
            raise
        except Exception as exc:
            internal_error = AgentError(
                "internal_error",
                "grading-agent operation failed",
                status=500,
                request_id=request_id,
            )
            with self._cache_lock:
                inflight["error"] = internal_error
                inflight["event"].set()
                self._inflight.pop(idempotency_key, None)
            raise internal_error from exc

        # 缓存的是经契约校验的建议副本；调用方修改返回对象不能污染后续幂等重放。
        with self._cache_lock:
            self._cache[idempotency_key] = (self.clock(), digest, copy.deepcopy(suggestion))
            while len(self._cache) > self.settings.idempotency_max_entries:
                self._cache.popitem(last=False)
            inflight["result"] = copy.deepcopy(suggestion)
            inflight["event"].set()
            self._inflight.pop(idempotency_key, None)
        return suggestion, False

    def _validate_governed_request(self, request, idempotency_key):
        request_id = request["request_id"]
        if idempotency_key != request_id:
            raise AgentError(
                "idempotency_conflict",
                "Idempotency-Key must equal request_id",
                status=409,
                request_id=request_id,
            )
        if request["model_policy"]["model_version"] != self.settings.model_version:
            raise AgentError(
                "invalid_request",
                "requested model version is not the configured governed model",
                status=400,
                request_id=request_id,
            )
        if request["prompt_version"] != self.settings.prompt_version:
            raise AgentError(
                "invalid_request",
                "requested prompt version is not the configured governed prompt",
                status=400,
                request_id=request_id,
            )

    def _wait_for_inflight(self, inflight, request_id):
        wait_seconds = (
            self.settings.model_queue_timeout_seconds
            + self.settings.model_timeout_seconds * (self.settings.model_max_retries + 1)
            + 5
        )
        # 等待发生在缓存锁外，否则执行者无法发布结果并唤醒重复请求。
        if not inflight["event"].wait(wait_seconds):
            raise AgentError(
                "model_timeout",
                "timed out waiting for the in-flight idempotent request",
                status=504,
                retryable=True,
                request_id=request_id,
            )
        if inflight["error"]:
            error = inflight["error"]
            raise error.copy(request_id)
        self._log(request_id, "replayed", attempts=inflight["result"]["telemetry"]["attempts"])
        return copy.deepcopy(inflight["result"])

    def _grade_uncached(self, request, route):
        started = time.monotonic()
        prior_error_codes = []
        usage = {}
        diagnostics = {}
        request_id = request["request_id"]
        with self.model.session(request_id):
            for attempt in range(self.settings.model_max_retries + 1):
                try:
                    try:
                        raw = self.model.request(
                            request,
                            repair_reason=prior_error_codes[-1] if prior_error_codes else None,
                        )
                    finally:
                        latest_usage = getattr(self.model, "last_usage", dict)()
                        usage = sum_model_usage(usage, latest_usage)
                        diagnostics = merge_attempt_diagnostics(
                            diagnostics, getattr(self.model, "last_execution_diagnostics", dict)(),
                            attempts=attempt + 1, fallback_usage=latest_usage)
                        self._log(request_id, "provider_attempt", attempt=attempt + 1,
                                  provider_request_id=getattr(self.model, "last_provider_request_id", lambda: "")(),
                                  finish_outcome=diagnostics["finish_outcome"], usage_status=diagnostics["usage_status"])
                    telemetry = {
                        "adapter": self.settings.adapter_type,
                        "provider": self.settings.provider_key,
                        "deployment": self.settings.deployment_key,
                        "region": self.settings.deployment_region,
                        "attempts": attempt + 1,
                        "repair_attempted": attempt > 0,
                        "prior_error_codes": list(prior_error_codes),
                        "elapsed_ms": round((time.monotonic() - started) * 1000),
                        "usage": usage,
                        "execution_diagnostics": diagnostics,
                    }
                    suggestion = normalize_model_output(
                        raw,
                        request,
                        route,
                        self.settings.model_version,
                        self.settings.prompt_version,
                        self.matrix.profile_id,
                        telemetry,
                        schemas=self.schemas,
                    )
                    self._log(request_id, "succeeded", attempts=attempt + 1, elapsed_ms=telemetry["elapsed_ms"])
                    return suggestion
                except AgentError as exc:
                    attach_failure(diagnostics, exc)
                    prior_error_codes.append(exc.code)
                    if attempt >= self.settings.model_max_retries or not self._repairable(exc):
                        self._log(
                            request_id,
                            "failed",
                            attempts=attempt + 1,
                            elapsed_ms=round((time.monotonic() - started) * 1000),
                            error_code=exc.code,
                        )
                        raise
        raise AgentError("internal_error", "grading attempt ended unexpectedly", request_id=request_id)

    @staticmethod
    def _repairable(error):
        return repairable_model_error(error)

    def _purge_cache(self):
        cutoff = self.clock() - self.settings.idempotency_ttl_seconds
        expired = [key for key, value in self._cache.items() if value[0] < cutoff]
        for key in expired:
            del self._cache[key]

    def prompt_snapshot(self):
        return self.prompt_registry.snapshot()

    def _log(self, request_id, status, **fields):
        self.logger({"event": "grading_agent_request", "request_id": request_id, "status": status, **fields})

    @staticmethod
    def _default_logger(event):
        print(json.dumps(event, ensure_ascii=True, separators=(",", ":")), flush=True)

"""图像阅卷 v3：先保存不含参考答案的学生观察，再按冻结量规比较。"""

import base64
import copy
import hashlib
import json
import math
import secrets
import struct
import threading
import time
import zlib
from collections import OrderedDict

from jsonschema import Draft202012Validator

from .errors import CIRCUIT_OPEN, AgentError
from .execution_diagnostics import attach_failure, merge_attempt_diagnostics
from .grading_schemas import load_schemas
from .image_grading_diagnostics import ImageGradingTrace, ImageProbeTrace
from .image_grading_prompts import (
    COMPARE_PREFIX_PROMPT,
    COMPARE_PROMPT,
    OBSERVE_PROMPT,
    PROBE_PROMPT,
    ImageGradingPrompts,
)
from .managed_model import _endpoint, create_managed_model
from .model import sum_model_usage

VERSION = "grading-image-v3"
OBSERVATION_PROMPT_VERSIONS = {OBSERVE_PROMPT, "student-observation-v3-20261021-r3",
                               "student-observation-v3-20261021-r2", "student-observation-v3-20261021"}
MODEL_BINDING_JSON_ESCAPES = str.maketrans({char: rf"\u{ord(char):04x}" for char in "<>&\u2028\u2029"})


def _object(properties):
    return {"type": "object", "additionalProperties": False, "properties": properties, "required": list(properties)}


TEXT = {"type": "string"}
BBOX = {"type": "array", "items": {"type": "number", "minimum": 0, "maximum": 1}, "minItems": 4, "maxItems": 4}
MODEL_BBOX = _object({key: {"type": "number", "minimum": 0, "maximum": 1} for key in ("left", "top", "right", "bottom")})
EVIDENCE = _object({"evidence_id": TEXT, "text": TEXT, "bbox": BBOX})
ANSWER = _object({"type": {"enum": ["text", "latex", "number", "interval", "parts"]}, "value": TEXT,
                  "parts": {"type": "array", "items": TEXT}})
MEMBER = _object({"question_id": TEXT, "presence": {"enum": ["present", "blank", "unreadable", "uncertain"]},
                  "confidence": {"type": "number", "minimum": 0, "maximum": 1},
                  "association": {"enum": ["matched", "unresolved"]},
                  "answer": {"anyOf": [ANSWER, {"type": "null"}]},
                  "evidence": {"type": "array", "items": EVIDENCE}})
# 部分兼容供应商会回显输入题号；只接受声明过且与 question_id 一致的题号，不丢弃任意未知字段。
MEMBER["properties"]["question_no"] = TEXT
MEMBER["properties"]["question_text"] = TEXT
MEMBER["properties"]["question_type"] = TEXT
OBSERVATION_SCHEMA = _object({"members": {"type": "array", "items": MEMBER}})
# 模型使用有名字的四条边，内部继续保存 xywh 数组；不凭“越界”猜测模型用了哪种坐标。
MODEL_OBSERVATION_SCHEMA = copy.deepcopy(OBSERVATION_SCHEMA)
MODEL_OBSERVATION_SCHEMA["properties"]["members"]["items"]["properties"]["evidence"]["items"]["properties"]["bbox"] = MODEL_BBOX
JUDGMENT = _object({"criterion_id": TEXT, "status": {"enum": ["supported", "contradicted", "uncertain"]},
                    "evidence_ids": {"type": "array", "items": TEXT}, "reason": TEXT})
COMPARISON_SCHEMA = _object({"judgments": {"type": "array", "items": JUDGMENT},
                             "student_feedback": TEXT, "teacher_note": TEXT})
_MODEL_BBOX_VALIDATOR = Draft202012Validator(MODEL_BBOX)
_OBSERVATION_VALIDATOR = Draft202012Validator(OBSERVATION_SCHEMA)
_COMPARISON_VALIDATOR = Draft202012Validator(COMPARISON_SCHEMA)


def _invalid(request_id="", message="image grading contract is invalid"):
    return AgentError("invalid_request", message, status=400, request_id=request_id)


def _has_distinct_ids(records, key):
    # 题目和评分点要先核对字符串标识，再查重。对象和数组属于无效输入，不能进入模型调用或命令缓存。
    ids = [record.get(key) if isinstance(record, dict) else None for record in records]
    return all(isinstance(value, str) and value for value in ids) and len(set(ids)) == len(ids)


def validate_input(payload):
    if not isinstance(payload, dict) or payload.get("schema_version") != VERSION:
        raise _invalid()
    request_id = payload.get("request_id")
    if (not isinstance(request_id, str) or not 8 <= len(request_id) <= 128
            or not isinstance(payload.get("input_version_id"), str) or not payload["input_version_id"]
            or not isinstance(payload.get("model_policy"), dict)):
        raise _invalid()
    text = payload.get("answer_text", "")
    image = payload.get("student_image")
    # 内部可以附上学生文字，仍须有原始裁片才能绑定观察证据。
    if not isinstance(text, str) or not isinstance(image, dict):
        raise _invalid(request_id)
    if payload.get("input_mode") != ("image_text" if text.strip() else "image"):
        raise _invalid(request_id)
    try:
        data = base64.b64decode(image["data"], validate=True)
        # 与网关一致，只核对 PNG 头部和尺寸。首块 IHDR 必须声明 13 字节，不能只凭块名读取宽高。
        valid = (image["role"] == "student_answer" and image["media_type"] == "image/png"
                 and 33 <= len(data) <= 5 * 1024 * 1024 and len(data) == image["byte_size"]
                 and hashlib.sha256(data).hexdigest() == image["sha256"]
                 and data[:8] == b"\x89PNG\r\n\x1a\n" and data[8:12] == struct.pack(">I", 13)
                 and data[12:16] == b"IHDR")
        if valid:
            width, height = struct.unpack(">II", data[16:24])
            valid = width > 0 and height > 0 and width * height <= 12_000_000
        if not valid:
            raise ValueError()
    except (KeyError, TypeError, ValueError) as exc:
        raise _invalid(request_id, "student image is invalid") from exc
    members = payload.get("members")
    if not isinstance(members, list) or not 1 <= len(members) <= 100 or not _has_distinct_ids(members, "question_id"):
        raise _invalid(request_id)
    return payload


def validate_observation(observation, request):
    """模型不能通过漏成员、重复归属或空输出把不确定输入变成空白。"""
    members = observation.get("members", []) if isinstance(observation, dict) else []
    for member in members if isinstance(members, list) else []:
        if not isinstance(member, dict):
            continue
        for evidence in member.get("evidence", []) if isinstance(member.get("evidence"), list) else []:
            if not isinstance(evidence, dict) or not isinstance(evidence.get("bbox"), dict):
                continue
            box = evidence["bbox"]
            if not _MODEL_BBOX_VALIDATOR.is_valid(box):
                raise AgentError("model_output_invalid", "observation evidence coordinates are invalid", status=502)
            evidence["bbox"] = [box["left"], box["top"], box["right"] - box["left"], box["bottom"] - box["top"]]
    if not _OBSERVATION_VALIDATOR.is_valid({"members": members}):
        raise AgentError("model_output_invalid", "observation schema is invalid", status=502)
    expected = {member["question_id"] for member in request["members"]}
    if len(members) != len(expected) or {member.get("question_id") for member in members} != expected:
        raise AgentError("model_output_invalid", "observation members do not match input", status=502)
    ids = set()
    question_numbers = {member["question_id"]: member.get("question_no", "") for member in request["members"]}
    for member in members:
        if "question_no" in member and member["question_no"] != question_numbers[member["question_id"]]:
            raise AgentError("model_output_invalid", "observation question number does not match input", status=502)
        presence, association, answer = member.get("presence"), member.get("association"), member.get("answer")
        if presence not in {"present", "blank", "unreadable", "uncertain"} or association not in {"matched", "unresolved"}:
            raise AgentError("model_output_invalid", "observation state is invalid", status=502)
        confidence = member.get("confidence")
        if type(confidence) not in {int, float} or not math.isfinite(confidence) or not 0 <= confidence <= 1:
            raise AgentError("model_output_invalid", "observation confidence is invalid", status=502)
        if (association == "unresolved" and (presence != "uncertain" or answer is not None)
                or presence != "present" and answer is not None
                or presence == "present" and (association != "matched" or not isinstance(answer, dict)
                                             or not (answer.get("value", "").strip() or any(value.strip() for value in answer.get("parts", [])))
                                             or not member.get("evidence"))):
            raise AgentError("model_output_invalid", "observation answer state is invalid", status=502)
        if presence == "blank" and not member.get("evidence"):
            raise AgentError("model_output_invalid", "blank observation requires image evidence", status=502)
        for evidence in member.get("evidence", []):
            bbox = evidence.get("bbox", [])
            # 六位小数的舍入容差只给右边和下边，左上角必须落在裁片内。
            if (not evidence.get("evidence_id") or evidence["evidence_id"] in ids or len(bbox) != 4
                    or any(not isinstance(v, (float, int)) or not math.isfinite(v) or v < 0 for v in bbox)
                    or bbox[0] >= 1 or bbox[1] >= 1
                    or bbox[2] <= 0 or bbox[3] <= 0 or bbox[0] + bbox[2] > 1.000001 or bbox[1] + bbox[3] > 1.000001):
                raise AgentError("model_output_invalid", "observation evidence is invalid", status=502)
            ids.add(evidence["evidence_id"])
    # 上下文回显不参与作答或证据；内部始终使用服务端冻结题干与题型，不能被模型覆盖。
    for member in members:
        for key in ("question_no", "question_text", "question_type"):
            member.pop(key, None)
    return observation


class ImageGradingApplication:
    """识别和评分共用同一个幂等域。数据库任务仍负责超时和跨重启恢复。"""

    def __init__(self, settings, model, *, receipts=None):
        self.settings, self.model = settings, model
        self.receipts = receipts
        self._schemas = load_schemas(settings.contract_root)
        self.prompts = ImageGradingPrompts(settings.prompt_root)
        self._lock = threading.Lock()
        self._cache, self._inflight = OrderedDict(), {}
        self._visual_capabilities = {}
        self._probe_lock = threading.Lock()
        self._probe_identities = {}
        self._probe_failures = {}
        self._automatic_probe_keys = {}

    @staticmethod
    def _model_binding(config):
        if not isinstance(config, dict) or not config.get("config_revision") or not config.get("model_version"):
            raise AgentError("visual_model_unavailable", "configure a school grading image model", status=503)
        fields = [config.get(key, "") for key in ("adapter_type", "provider_key", "base_url", "model_name", "model_version", "config_revision")]
        fields[2] = fields[2].rstrip("/")
        # 网关对这组字段使用 Go JSON 默认转义。模型名含这些字符时，也必须得到同一个已冻结绑定。
        material = json.dumps(fields, ensure_ascii=False, separators=(",", ":")).translate(MODEL_BINDING_JSON_ESCAPES)
        return hashlib.sha256(material.encode("utf-8")).hexdigest()

    @classmethod
    def _capability_key(cls, config):
        # 网关生成的连接版本含学校和连接标识。同校换选或新考试可复用证据，旧请求缺此字段则按选择版本隔离。
        revision = config.get("capability_revision") if isinstance(config, dict) else None
        if not revision:
            return cls._model_binding(config)
        identity = dict(config, config_revision=revision)
        return cls._model_binding(identity)

    def _ensure_visual_capability(self, config, request_id):
        capability_key = self._capability_key(config)
        if self.receipts is not None:
            # 管理员换身份重测通过后，最新能力优先于先前自动探测的暂时失败。
            if self.receipts.lookup("v3-capability", request_id, capability_key, storage_id=capability_key):
                return
            probe_key = "automatic-image-probe-" + secrets.token_hex(16)
            try:
                self._shared_probe(config, probe_key, self._model_binding(config), capability_key, automatic=True)
            except AgentError as exc:
                raise exc.copy(request_id) from exc
            return

        # 无共享回执时，首次正式请求在本进程内重建图片证据。同一连接在 TTL 内共用探测身份。
        with self._lock:
            capability = self._visual_capabilities.get(capability_key)
            if isinstance(capability, AgentError):
                raise capability.copy(request_id)
            if capability:
                return
            now = time.monotonic()
            for cached_key, (created, probe_key) in list(self._automatic_probe_keys.items()):
                if now - created > self.settings.idempotency_ttl_seconds:
                    self._automatic_probe_keys.pop(cached_key)
                    self._probe_identities.pop(probe_key, None)
                    self._probe_failures.pop(probe_key, None)
            if capability_key not in self._automatic_probe_keys:
                self._automatic_probe_keys[capability_key] = (now, "automatic-image-probe-" + secrets.token_hex(16))
            probe_key = self._automatic_probe_keys[capability_key][1]
        try:
            with self._probe_lock:
                self._local_probe(config, probe_key, self._model_binding(config), capability_key, automatic=True)
        except AgentError as exc:
            raise exc.copy(request_id) from exc

    def _validate_probe_request(self, payload, key):
        # 直接调用也要在读取缓存或主动探测前校验。非布尔的 status_only 不能变成计费请求。
        request_id = payload.get("request_id", "") if isinstance(payload, dict) else ""
        if not isinstance(request_id, str) or not 8 <= len(request_id) <= 128:
            raise _invalid()
        if request_id != key or not self._schemas["v3/probe.request"].is_valid(payload):
            raise _invalid(request_id)
        config = payload["managed_model"]
        # 只读状态不会构造供应商适配器，也要拒绝无法用于正式请求的连接。
        try:
            endpoint = _endpoint(config["base_url"])
        except ValueError as exc:
            raise _invalid(request_id) from exc
        if (any(not value.strip() for value in config.values())
                or config["adapter_type"] == "dashscope_native"
                and (endpoint.hostname != "dashscope.aliyuncs.com" or endpoint.path.rstrip("/") != "/api/v1")):
            raise _invalid(request_id)
        return config

    def probe(self, payload, key):
        """合成图探测验证本配置的实际图片通路；不据模型名或 modalities 标签判定。"""
        config = self._validate_probe_request(payload, key)
        request_id = payload["request_id"]
        binding = self._model_binding(config)
        capability_key = self._capability_key(config)
        if payload.get("status_only") is True:
            if self.receipts is None:
                with self._lock:
                    existing = self._visual_capabilities.get(capability_key)
            else:
                try:
                    existing = self.receipts.lookup("v3-capability", request_id, capability_key, storage_id=capability_key)
                except AgentError as exc:
                    if exc.code != "visual_model_unavailable":
                        raise
                    existing = exc
            status = "failed" if isinstance(existing, AgentError) else "passed" if existing else "not_checked"
            reason = existing.code if isinstance(existing, AgentError) else "" if existing else "visual_model_probe_required"
            return {"schema_version": VERSION, "request_id": request_id, "vision_probe_status": status,
                    "vision_probe_reason": reason, "cache_hit": bool(existing),
                    "capability": {"model_binding": binding, "config_revision": config["config_revision"],
                                   "visual_supported": status == "passed"}}, True
        if self.receipts is not None:
            result, replayed = self._shared_probe(config, request_id, binding, capability_key)
        else:
            with self._probe_lock:
                result, replayed = self._local_probe(config, request_id, binding, capability_key)
        # 沿用 v3 主动探测的响应形状。重放省略空原因，首次成功和只读状态保留该字段。
        if replayed:
            result.pop("vision_probe_reason", None)
        return result, replayed

    def _shared_probe(self, config, request_id, binding, capability_key, *, automatic=False):
        timeout = self.settings.model_timeout_seconds + 5

        def measure():
            if not automatic:
                return self._measure_probe(config, request_id, binding)
            # 只有持有连接占位的进程能检查自动探测的暂时失败。显式探测可以换请求重试。
            result, _ = self.receipts.run(
                "v3-auto-failure", request_id, capability_key, timeout,
                lambda: self._measure_probe(config, request_id, binding),
                lambda error: error.code == "visual_model_unavailable" and not self._definitive_probe_failure(error),
                storage_id=capability_key, cache_success=False,
            )
            return result

        def check():
            # 仅连接回执能放行新的学生图。它过期后必须重测，不能沿用稍后写入的显式请求回执。
            result, cached = self.receipts.run(
                "v3-capability", request_id, capability_key, timeout, measure, self._definitive_probe_failure,
                storage_id=capability_key,
            )
            result["cache_hit"] = cached
            return result

        if automatic:
            result, replayed = check(), False
        else:
            # 同一显式请求不能换选配置或连接版本后继续复用原来的验证结果。
            digest = hashlib.sha256((binding + capability_key).encode()).hexdigest()
            result, replayed = self.receipts.run(
                "v3-probe", request_id, digest, timeout, check, lambda error: error.code == "visual_model_unavailable",
            )
        # 复用的是图片能力证据，响应仍要绑定本次选择的配置版本和请求 ID。
        result["capability"].update(model_binding=binding, config_revision=config["config_revision"])
        result.update(request_id=request_id, cache_hit=replayed or result["cache_hit"])
        return result, result["cache_hit"]

    def _local_probe(self, config, request_id, binding, capability_key, *, automatic=False):
        # 自动身份由连接版本生成。同校换选仍共用该次暂时故障，显式请求还必须匹配选择版本。
        identity = capability_key if automatic else (binding, capability_key)
        if request_id in self._probe_identities and self._probe_identities[request_id] != identity:
            raise AgentError("idempotency_conflict", "probe configuration changed", status=409, request_id=request_id)
        self._probe_identities[request_id] = identity
        if request_id in self._probe_failures:
            raise self._probe_failures[request_id].copy(request_id)
        with self._lock:
            existing = self._visual_capabilities.get(capability_key)
        if existing:
            if isinstance(existing, AgentError):
                raise existing.copy(request_id)
            cached = copy.deepcopy(existing)
            cached["capability"].update(model_binding=binding, config_revision=config["config_revision"])
            return {**cached, "request_id": request_id, "vision_probe_status": "passed", "cache_hit": True}, True
        try:
            result = self._measure_probe(config, request_id, binding)
        except AgentError as error:
            if error.code == "visual_model_unavailable":
                with self._lock:
                    if self._definitive_probe_failure(error):
                        self._visual_capabilities[capability_key] = error
                    self._probe_failures[request_id] = error
            raise
        with self._lock:
            self._visual_capabilities[capability_key] = copy.deepcopy(result)
        return result, False

    @staticmethod
    def _definitive_probe_failure(error):
        # 对外统一返回图片探测失败。与供应商熔断一致，限流和所有 5xx 都不能当作能力证据。
        cause = error.__cause__
        return (error.code == "visual_model_unavailable" and isinstance(cause, AgentError)
                and cause.code not in {"model_unavailable", "model_timeout", "model_rate_limited"}
                and cause.upstream_http_status != 429 and (cause.upstream_http_status or 0) < 500)

    def _measure_probe(self, config, request_id, binding):
        model = create_managed_model(self.settings, config)
        names, png = _probe_png()
        schema = _object({"colors": {"type": "array", "minItems": 9, "maxItems": 9,
                                    "items": {"enum": ["red", "green", "blue", "yellow"]}}})
        messages = [{"role": "system", "content": self.prompts.probe},
                    {"role": "user", "content": [{"type": "image_url", "image_url": {"url": "data:image/png;base64," + base64.b64encode(png).decode()}}]}]
        trace = ImageProbeTrace(request_id, model)
        trace.bind_request(messages, schema, prompt_variant=PROBE_PROMPT)
        original_transport = getattr(model, "transport", None)
        if original_transport is not None:
            model.transport = trace.transport(original_transport)
        try:
            with trace.active(), model.session(request_id):
                output = model.request_structured(request_id, messages, schema, "image_transport_probe_v3")
                if not trace.metadata["attempts"]:
                    trace.capture(output)
                observed = output.get("colors")
                trace.metadata["probe_validation"] = {
                    "expected_colors": names,
                    "observed_colors": observed if isinstance(observed, list) and len(observed) == 9 and all(isinstance(color, str) and color in {"red", "green", "blue", "yellow"} for color in observed) else None,
                    "matches": observed == names,
                }
                if output.get("colors") != names:
                    raise AgentError("visual_model_unavailable", "selected model did not read the visual probe", status=422, request_id=request_id)
                result = {"schema_version": VERSION, "request_id": request_id,
                          "vision_probe_status": "passed", "vision_probe_reason": "", "cache_hit": False,
                          "capability": {"model_binding": binding, "config_revision": config["config_revision"],
                                         "model_version": config["model_version"], "visual_supported": True,
                                         "prompt_version": PROBE_PROMPT},
                          "telemetry": {"attempts": 1, "usage": model.last_usage(),
                                        "execution_diagnostics": model.last_execution_diagnostics()}}
                # 本次结果会成为后续学生图的放行依据，写入连接回执之前必须连同用量一起核验。
                if not self._schemas["v3/probe.response"].is_valid(result):
                    raise AgentError("model_output_invalid", "image probe response is invalid", status=502,
                                     request_id=request_id)
        except AgentError as exc:
            trace.metadata["probe_failure"] = {"code": exc.code, "http_status": exc.status, "retryable": exc.retryable, **exc.upstream_diagnostics()}
            trace.finish("failed", [], [exc.code])
            if exc.code == CIRCUIT_OPEN:
                # 熔断未发送色块；恢复后的同一探测仍须真实验证图片能力。
                raise
            error = AgentError("visual_model_unavailable", "selected grading model failed its visual capability probe", status=422, request_id=request_id,
                               execution_diagnostics=exc.execution_diagnostics)
            raise error from exc
        except Exception:
            trace.finish("failed", [], ["internal_error"])
            raise
        else:
            trace.finish("succeeded", [], [])
        finally:
            if original_transport is not None:
                model.transport = original_transport
        return result

    def execute(self, payload, key, operation):
        request = validate_input(copy.deepcopy(payload))
        request_id = request["request_id"]
        if key != request_id or operation not in {"observe", "grade"}:
            raise _invalid(request_id)
        if operation == "observe" and any(name in request for name in ("rubric", "frozen_reference", "observation")):
            raise _invalid(request_id, "student observation must not receive reference material")
        if operation == "grade":
            rubric = request.get("rubric", {})
            points = rubric.get("points", []) if isinstance(rubric, dict) else []
            if (len(request["members"]) != 1 or not isinstance(points, list) or not points or not rubric.get("version")
                    or rubric.get("deductions") or not _has_distinct_ids(points, "id")
                    or any(type(point.get("score")) not in {int, float}
                           or not math.isfinite(point["score"]) or point["score"] <= 0 for point in points)):
                raise _invalid(request_id, "frozen rubric is invalid or unsupported")
        policy = request.get("model_policy", {})
        comparison_prompt = policy.get("prompt_version") or COMPARE_PROMPT
        if operation == "grade" and comparison_prompt not in (COMPARE_PROMPT, COMPARE_PREFIX_PROMPT):
            raise _invalid(request_id, "requested image comparison prompt version is not supported")
        config = request.get("managed_model")
        # 内部调用可省略部分量规元数据，学校连接与显式探测仍须使用同一契约。
        # 未配置的旧调用沿用 _model_binding 的不可用错误，不能借用全局模型。
        if config is not None and config != {}:
            self._validate_probe_request({"request_id": request_id, "managed_model": config}, key)
        binding = self._model_binding(config)
        if policy.get("model_version") != config["model_version"]:
            raise _invalid(request_id, "requested model version is not configured")
        digest = hashlib.sha256(json.dumps([operation, request], sort_keys=True, ensure_ascii=False).encode()).hexdigest()
        if self.receipts is not None:
            # 探测失败只由探测回执重放。学生图尚未派发，恢复后同一评分请求应能继续。
            capability_verified = False

            def infer():
                nonlocal capability_verified
                self._ensure_visual_capability(config, request_id)
                capability_verified = True
                return self._run_model(request, operation, binding, comparison_prompt)

            timeout = self.settings.model_queue_timeout_seconds + self.settings.model_timeout_seconds * 3 + 10
            return self.receipts.run("v3", request_id, digest, timeout, infer,
                                     lambda error: capability_verified and self._terminal_failure(error))
        self._ensure_visual_capability(config, request_id)
        with self._lock:
            now = time.monotonic()
            for cache_key, entry in list(self._cache.items()):
                if now - entry[0] > self.settings.idempotency_ttl_seconds:
                    self._cache.pop(cache_key)
            existing = self._cache.get(key)
            if existing:
                if existing[1] != digest:
                    raise AgentError("idempotency_conflict", "request identity changed", status=409, request_id=request_id)
                if isinstance(existing[2], AgentError):
                    raise existing[2].copy(request_id)
                return copy.deepcopy(existing[2]), True
            inflight = self._inflight.get(key)
            owner = inflight is None
            if owner:
                inflight = {"digest": digest, "event": threading.Event()}
                self._inflight[key] = inflight
            elif inflight["digest"] != digest:
                raise AgentError("idempotency_conflict", "request identity changed", status=409, request_id=request_id)
        if not owner:
            if not inflight["event"].wait(self.settings.model_timeout_seconds * 2 + 10):
                raise AgentError("model_timeout", "image request is still running", status=504, request_id=request_id)
            if "error" in inflight:
                raise inflight["error"].copy(request_id)
            return copy.deepcopy(inflight["result"]), True
        try:
            result = self._run_model(request, operation, binding, comparison_prompt)
        except AgentError as error:
            with self._lock:
                if self._terminal_failure(error):
                    self._cache[key] = (time.monotonic(), digest, error.copy())
                    while len(self._cache) > self.settings.idempotency_max_entries:
                        self._cache.popitem(last=False)
                inflight["error"] = error
                self._inflight.pop(key, None)
                inflight["event"].set()
            raise
        with self._lock:
            self._cache[key] = (time.monotonic(), digest, copy.deepcopy(result))
            while len(self._cache) > self.settings.idempotency_max_entries:
                self._cache.popitem(last=False)
            inflight["result"] = copy.deepcopy(result)
            self._inflight.pop(key, None)
            inflight["event"].set()
        return result, False

    @staticmethod
    def _terminal_failure(error):
        # 本机熔断和明确的限流拒绝允许退避重试。未知派发结果或模型坏输出不能重复收费。
        locally_blocked = error.code == CIRCUIT_OPEN and not (error.execution_diagnostics or {}).get("provider_request_count")
        return not locally_blocked and not (error.retryable and error.upstream_http_status in {429, 503})

    def _run_model(self, request, operation, binding, comparison_prompt):
        request_id = request["request_id"]
        try:
            model = create_managed_model(self.settings, request["managed_model"])
            trace = ImageGradingTrace(request, operation, model)
            trace.metadata["versions"].update(observation=OBSERVE_PROMPT)
            if operation == "grade":
                trace.metadata["versions"]["comparison"] = comparison_prompt
            original_transport = getattr(model, "transport", None)
            if original_transport is not None:
                model.transport = trace.transport(original_transport)
            with trace.active():
                try:
                    result = self._execute(request, operation, model, binding, trace)
                except Exception as exc:
                    trace.finish("failed", [], [exc.code if isinstance(exc, AgentError) else "internal_error"])
                    raise
                else:
                    trace.finish("succeeded", [], [])
                    return result
                finally:
                    if original_transport is not None:
                        model.transport = original_transport
        except Exception as exc:
            error = exc if isinstance(exc, AgentError) else AgentError("internal_error", "image grading failed", status=500, request_id=request_id)
            error.request_id = request_id
            if error.upstream_http_status in {429, 503}:
                error.retryable = True
            if error is exc:
                raise
            raise error from exc

    def _messages(self, request, system, facts, *, student_observation=None):
        # 仅新版比较拆出固定题块。排序嵌套键以避免等价量规对象因序列化顺序不同而错失共同前缀。
        if student_observation is None:
            parts = [{"type": "text", "text": json.dumps(facts, ensure_ascii=False)}]
        else:
            parts = [
                {"type": "text", "text": json.dumps(facts, ensure_ascii=False, sort_keys=True, separators=(",", ":"))},
                {"type": "text", "text": json.dumps({"student_observation": student_observation}, ensure_ascii=False)},
            ]
        if request.get("student_image"):
            image = request["student_image"]
            parts.append({"type": "image_url", "image_url": {"url": "data:" + image["media_type"] + ";base64," + image["data"]}})
        return [{"role": "system", "content": system}, {"role": "user", "content": parts}]

    def _execute(self, request, operation, model, binding, trace=None):
        request_id = request["request_id"]
        started, usage, count = time.monotonic(), {}, 0
        diagnostics = None
        def checked_observation(raw):
            try:
                return validate_observation(raw, request)
            except AgentError as exc:
                if diagnostics:
                    attach_failure(diagnostics, exc)
                raise
        def invalid_output(message):
            error = AgentError("model_output_invalid", message, status=502, request_id=request_id)
            if diagnostics:
                attach_failure(diagnostics, error)
            return error
        def invoke(suffix, messages, schema, name):
            nonlocal count, usage, diagnostics
            count += 1
            if trace is not None:
                trace.bind_request(messages, schema, prompt_variant=name)
            try:
                value = model.request_structured(request_id + suffix, messages, schema, name)
            except AgentError as exc:
                latest = exc.execution_diagnostics or getattr(model, "last_execution_diagnostics", lambda: None)()
                exc.execution_diagnostics = merge_attempt_diagnostics(diagnostics, latest, attempts=count, failure=exc)
                if (exc.code == "model_unavailable" and latest and latest.get("provider_request_count", 0) > 0
                        and exc.upstream_http_status is None):
                    raise AgentError("model_dispatch_unknown", "provider acceptance could not be determined", status=502,
                                     request_id=request_id, execution_diagnostics=exc.execution_diagnostics) from exc
                raise
            latest_usage = getattr(model, "last_usage", dict)()
            usage = sum_model_usage(usage, latest_usage)
            latest = getattr(model, "last_execution_diagnostics", lambda: None)()
            # 每次只补本次调用用量；传累计值会重复计算上一次观察的 token。
            diagnostics = merge_attempt_diagnostics(diagnostics, latest, attempts=count, fallback_usage=latest_usage)
            return value
        with model.session(request_id):
            observation = request.get("observation")
            if observation is not None:
                if (observation.get("input_version_id") != request["input_version_id"]
                        or observation.get("crop_sha256") != request.get("student_image", {}).get("sha256", "")
                        or observation.get("prompt_version") not in OBSERVATION_PROMPT_VERSIONS
                        or observation.get("model_binding") != (request.get("observation_source_binding") or binding)):
                    raise _invalid(request_id, "observation does not match input version")
                checked_observation(observation)
            else:
                question_type = request["members"][0].get("question_type")
                task = ("group_mapping" if len(request["members"]) > 1 else "fill_observation" if question_type in {"fill_blank", "numeric"}
                        else "choice_observation" if question_type in {"single_choice", "multiple_choice"} else "steps_observation")
                # 手动选字段，禁止把包含参考答案和冻结量规的整个 request 送给观察模型。
                facts = {"members": [{key: member.get(key, "") for key in ("question_id", "question_no", "question_type", "question_text")} for member in request["members"]],
                         "student_text": request.get("answer_text", ""), "task": task}
                raw = invoke(":observe", self._messages(request, self.prompts.observation[task], facts), MODEL_OBSERVATION_SCHEMA, "student_observation_v3")
                # 只冻结原图首轮转写；不再做区间端点复读，避免后一次读法覆盖已读对的手写符号。
                observation = checked_observation(raw)
                observation.update(schema_version=VERSION, input_version_id=request["input_version_id"],
                                   crop_sha256=request.get("student_image", {}).get("sha256", ""), prompt_version=OBSERVE_PROMPT, model_binding=binding)
            result = {"schema_version": VERSION, "request_id": request_id, "observation": observation}
            if operation == "grade":
                rubric = request.get("rubric", {})
                points = rubric.get("points", [])
                if len(request["members"]) != 1 or not points:
                    raise _invalid(request_id, "frozen rubric is required")
                # 角色只表示本次独立核对职责；A/B 和仲裁均不接收其它角色的分数，避免照抄已有结论。
                comparison_prompt = request["model_policy"].get("prompt_version") or COMPARE_PROMPT
                if comparison_prompt == COMPARE_PREFIX_PROMPT:
                    # 冻结材料保持为用户数据；学生观察、裁图和本次输入标识都留在尾部，各答卷仍独立请求。
                    question = {key: request["members"][0].get(key, "") for key in ("question_id", "question_no", "question_type", "question_text")}
                    facts = {"review_role": request.get("agent_role", "single"), "question": question,
                             "frozen_rubric": rubric, "frozen_reference": request.get("frozen_reference")}
                    messages = self._messages(request, self.prompts.comparison[comparison_prompt], facts, student_observation=observation)
                    prompt_variant = "frozen_rubric_comparison_v3_prefix_v1"
                else:
                    # 已领取旧版任务继续使用原消息顺序，避免同一请求在升级重试时切换提示词版本。
                    facts = {"student_observation": observation, "frozen_rubric": rubric,
                             "frozen_reference": request.get("frozen_reference"), "question": request["members"][0]}
                    facts["review_role"] = request.get("agent_role", "single")
                    messages = self._messages(request, self.prompts.comparison[comparison_prompt], facts)
                    prompt_variant = "frozen_rubric_comparison_v3"
                compared = invoke(":compare", messages, COMPARISON_SCHEMA, prompt_variant)
                if not _COMPARISON_VALIDATOR.is_valid(compared):
                    raise invalid_output("rubric comparison is invalid")
                expected = {point["id"] for point in points}
                judgments = compared.get("judgments", [])
                evidence_ids = {item["evidence_id"] for member in observation["members"] for item in member["evidence"]}
                if len(judgments) != len(expected) or {j.get("criterion_id") for j in judgments} != expected:
                    raise invalid_output("rubric coverage is invalid")
                member = observation["members"][0]
                for judgment in judgments:
                    # 同一学生证据可以支撑不同评分点，但一个评分点不能重复引用它。
                    cited = judgment["evidence_ids"]
                    if (not judgment["reason"].strip() or len(set(cited)) != len(cited)
                            or any(eid not in evidence_ids for eid in cited)
                            or judgment["status"] == "supported" and (not cited or member["presence"] != "present" or member["association"] != "matched")):
                        raise invalid_output("criterion evidence is invalid")
                result.update(compared)
                result.update(model_version=request["managed_model"]["model_version"], prompt_version=comparison_prompt,
                              rubric_version=rubric.get("version", ""), needs_human_review=True)
            result["telemetry"] = {"adapter": request["managed_model"]["adapter_type"], "provider": request["managed_model"]["provider_key"],
                                   "deployment": request["managed_model"]["config_revision"], "region": "managed",
                                   "attempts": max(1, count), "repair_attempted": False, "prior_error_codes": [],
                                   "elapsed_ms": int((time.monotonic() - started) * 1000), "usage": usage, "execution_diagnostics": diagnostics}
            # HTTP 发包时再拦已来不及，错误结果不能作为成功回执供本机或其他副本重放。
            schema = self._schemas["v3/observe.response" if operation == "observe" else "v3/response"]
            if not schema.is_valid(result):
                raise invalid_output("image grading response is invalid")
            return result


def _probe_png():
    colors = {"red": (255, 0, 0), "green": (0, 255, 0), "blue": (0, 0, 255), "yellow": (255, 255, 0)}
    names = [secrets.choice(list(colors)) for _ in range(9)]
    pixels = bytearray()
    for row in range(96):
        pixels.append(0)
        for column in range(96):
            pixels.extend(colors[names[(row // 32) * 3 + column // 32]])
    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data) & 0xffffffff)
    return names, b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", 96, 96, 8, 2, 0, 0, 0)) + chunk(b"IDAT", zlib.compress(pixels)) + chunk(b"IEND", b"")

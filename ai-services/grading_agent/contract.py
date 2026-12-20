import math

from .errors import AgentError, InvalidServiceResponse
from .grading_schemas import bundled_schemas
from .grading_taxonomy_generated import MODEL_RISK_FLAG_MAP
from .guardrails import normalize_evidence_text

SCHEMA_VERSION = "grading-agent-v1"
OCR_REVIEW_THRESHOLD = 0.85
_FORBIDDEN_REQUEST_FIELDS = {
    "tenant_id",
    "student_id",
    "student_name",
    "student_no",
    "final_score",
    "published_score",
}


def _fail(message, request_id="", code="invalid_request", status=400):
    raise AgentError(code, message, status=status, request_id=request_id)


def _is_number(value):
    return type(value) is int or (type(value) is float and math.isfinite(value))


def _exact_fields(value, expected, field, request_id):
    if not isinstance(value, dict):
        _fail(f"{field} must be an object", request_id)
    if set(value) != expected:
        _fail(f"{field} fields are invalid", request_id)


def validate_request(payload, *, schemas=None):
    if not isinstance(payload, dict):
        _fail("request body must be an object")
    request_id = _request_id(payload)
    if _FORBIDDEN_REQUEST_FIELDS.intersection(payload):
        _fail("request contains forbidden identity or final-grade fields", request_id)
    validator = (schemas if schemas is not None else bundled_schemas())["v1/request"]
    if not validator.is_valid(payload):
        constraint = payload.get("output_constraint")
        if isinstance(constraint, dict) and constraint.get("allow_model_final_score") is True:
            _fail("output_constraint must deny model final-score authority", request_id)
        _fail("request fields are invalid", request_id)
    validate_rubric_binding(payload, request_id)
    return payload


def _request_id(payload):
    value = payload.get("request_id")
    return value if isinstance(value, str) and 8 <= len(value) <= 128 else ""


def validate_rubric_binding(request, request_id):
    # 先由各版本契约校验字段，再检查去空白、冻结版本和跨字段约束。两版共用这些业务规则。
    if len(request_id.strip()) < 8:
        _fail("request_id is too short", request_id)
    rubric = request["rubric"]
    if (any(not request[key].strip() for key in ("question_id", "answer_segment_id", "question_text",
                                                 "answer_text", "rubric_version", "prompt_version"))
            or not rubric["rubric_id"].strip() or not request["model_policy"]["model_version"].strip()
            or any(not signal.strip() for signal in request["prompt_guard"]["signals"])):
        _fail("request contains a blank field", request_id)
    if rubric["rubric_version"] != request["rubric_version"]:
        _fail("rubric version does not match request", request_id)
    if rubric["question_type"] != request["question_type"]:
        _fail("rubric question type does not match request", request_id)
    if not math.isclose(rubric["max_score"], request["max_score"], abs_tol=1e-6):
        _fail("rubric max score does not match request", request_id)

    point_ids = set()
    aliases = set()
    total = 0.0
    for point in rubric["points"]:
        if not point["id"].strip() or not point["description"].strip():
            _fail("rubric point is blank", request_id)
        if point["id"] in point_ids:
            _fail("rubric point ids must be unique", request_id)
        point_ids.add(point["id"])
        total += point["score"]
        # 别名按证据匹配的同一套规则归一化，不能由不同采分点共享。
        for alias in point["aliases"]:
            normalized = normalize_evidence_text(alias)
            if not normalized or normalized in aliases:
                _fail("rubric aliases must not be shared", request_id)
            aliases.add(normalized)
        if point["match_policy"] == "strict_alias" and not point["aliases"]:
            _fail("strict_alias points must define aliases", request_id)
    if not rubric["allow_partial_total"] and not math.isclose(total, rubric["max_score"], abs_tol=1e-6):
        _fail("rubric point total must equal max_score", request_id)


def normalize_model_output(raw, request, route, model_version, prompt_version, profile_id, telemetry, *, schemas=None):
    request_id = request["request_id"]
    _validate_model_envelope(raw, request)
    # 分类先于证据校验；严格别名不命中的点降为缺失，并丢弃它引用的证据。
    matched, missing, rejected_evidence_ids = _classify_model_points(raw, request)
    evidence = _normalize_model_evidence(raw, request, matched, rejected_evidence_ids)
    risk_flags = _model_risk_flags(raw, request, telemetry)

    # 只对证据校验后保留的采分点重算建议总分，不采用模型自行报告的总分。
    score = sum(point["score"] for point in matched)
    feedback, teacher_note = _review_feedback(request, matched, missing)
    suggestion = {
        "schema_version": SCHEMA_VERSION,
        "request_id": request_id,
        "status": "suggestion",
        "delivery": route["delivery"],
        "suggested_score": max(0, min(score, request["max_score"])),
        "max_score": request["max_score"],
        # 模型自报置信度尚未校准，不能把它转换成可自动放行的可靠度。
        "confidence": 0,
        "matched_points": matched,
        "missing_points": missing,
        "deductions": [],
        "evidence": evidence,
        "risk_flags": risk_flags,
        "needs_human_review": True,
        "student_feedback": feedback,
        "teacher_note": teacher_note,
        "model_version": model_version,
        "prompt_version": prompt_version,
        "rubric_version": request["rubric_version"],
        "capability_profile": profile_id,
        "mock": False,
        "telemetry": telemetry,
    }
    validate_suggestion(suggestion, request, schemas=schemas)
    return suggestion


def _validate_model_envelope(raw, request):
    request_id = request["request_id"]
    expected = {
        "suggested_score",
        "confidence",
        "matched_points",
        "missing_points",
        "deductions",
        "evidence",
        "risk_flags",
        "needs_human_review",
        "student_feedback",
        "teacher_note",
    }
    if not isinstance(raw, dict):
        _fail_model("model output must be an object", request_id)
    if set(raw) != expected:
        _fail_model("model output fields do not match the required schema", request_id)
    _number_model(raw["suggested_score"], "suggested_score", request_id, 0, request["max_score"])
    _number_model(raw["confidence"], "confidence", request_id, 0, 1)
    if raw["deductions"] != []:
        _fail_model("model deductions are not enabled for this profile", request_id)
    if not isinstance(raw["needs_human_review"], bool):
        _fail_model("needs_human_review must be boolean", request_id)
    if not isinstance(raw["student_feedback"], str) or not raw["student_feedback"].strip():
        _fail_model("student_feedback must be non-empty", request_id)
    if not isinstance(raw["teacher_note"], str) or not raw["teacher_note"].strip():
        _fail_model("teacher_note must be non-empty", request_id)


def _classify_model_points(raw, request):
    request_id = request["request_id"]
    rubric_points = {point["id"]: point for point in request["rubric"]["points"]}
    classified = set()
    matched = []
    missing = []
    rejected_evidence_ids = set()
    for index, item in enumerate(_model_array(raw, "matched_points", request_id, 100)):
        point = _validate_matched_point(item, index, rubric_points, classified, request_id)
        point_id = item["rubric_point_id"]
        classified.add(point_id)
        if _strict_alias_not_found(point, request["answer_text"]):
            missing.append({"rubric_point_id": point_id, "label": point["description"], "reason": "strict_alias_not_found"})
            rejected_evidence_ids.update(item["evidence_ids"])
            continue
        matched.append({
            "rubric_point_id": point_id,
            "label": point["description"],
            "score": item["score"],
            "evidence_ids": list(item["evidence_ids"]),
        })

    for index, item in enumerate(_model_array(raw, "missing_points", request_id, 100)):
        point = _validate_missing_point(item, index, rubric_points, classified, request_id)
        point_id = item["rubric_point_id"]
        classified.add(point_id)
        missing.append({"rubric_point_id": point_id, "label": point["description"], "reason": item["reason"]})
    if classified != set(rubric_points):
        _fail_model("model must classify every rubric point exactly once", request_id)
    return matched, missing, rejected_evidence_ids


def _validate_matched_point(item, index, rubric_points, classified, request_id):
    if not isinstance(item, dict) or set(item) != {"rubric_point_id", "score", "evidence_ids"}:
        _fail_model(f"matched_points[{index}] is invalid", request_id)
    point_id = item.get("rubric_point_id")
    if not isinstance(point_id, str) or not point_id.strip():
        _fail_model("matched rubric point id must be non-empty", request_id)
    point = rubric_points.get(point_id)
    if not point or point_id in classified:
        _fail_model("model referenced an unknown or duplicate rubric point", request_id)
    _number_model(item.get("score"), "matched point score", request_id, 0, point["score"])
    if not isinstance(item.get("evidence_ids"), list) or not item["evidence_ids"]:
        _fail_model("matched rubric point must link evidence", request_id)
    for evidence_id in item["evidence_ids"]:
        if not isinstance(evidence_id, str) or not evidence_id.strip():
            _fail_model("evidence id must be non-empty", request_id)
    if len(set(item["evidence_ids"])) != len(item["evidence_ids"]):
        _fail_model("matched rubric point contains duplicate evidence links", request_id)
    return point


def _strict_alias_not_found(point, answer_text):
    if point["match_policy"] != "strict_alias":
        return False
    answer = normalize_evidence_text(answer_text)
    return not any(normalize_evidence_text(alias) in answer for alias in point["aliases"])


def _validate_missing_point(item, index, rubric_points, classified, request_id):
    if not isinstance(item, dict) or set(item) != {"rubric_point_id", "reason"}:
        _fail_model(f"missing_points[{index}] is invalid", request_id)
    point_id = item.get("rubric_point_id")
    if not isinstance(point_id, str) or not point_id.strip():
        _fail_model("missing rubric point id must be non-empty", request_id)
    point = rubric_points.get(point_id)
    if not point or point_id in classified:
        _fail_model("model referenced an unknown or duplicate missing rubric point", request_id)
    if not isinstance(item.get("reason"), str) or not item["reason"].strip():
        _fail_model("missing point reason must be non-empty", request_id)
    return point


def _normalize_model_evidence(raw, request, matched, rejected_evidence_ids):
    request_id = request["request_id"]

    evidence_by_id = {}
    evidence = []
    accepted_points = {point["rubric_point_id"] for point in matched}
    for index, item in enumerate(_model_array(raw, "evidence", request_id, 200)):
        _validate_evidence_identity(item, index, request_id)
        evidence_id = item["evidence_id"]
        rubric_point_id = item["rubric_point_id"]
        if evidence_id in rejected_evidence_ids:
            continue
        if evidence_id in evidence_by_id:
            _fail_evidence("model emitted duplicate evidence ids", request_id)
        if rubric_point_id not in accepted_points:
            continue
        _validate_evidence_excerpt(item, request)
        normalized = {
            "evidence_id": evidence_id,
            "rubric_point_id": rubric_point_id,
            "text_excerpt": item["text_excerpt"],
            "location": "answer_text",
            "confidence": item["confidence"],
        }
        evidence_by_id[evidence_id] = normalized
        evidence.append(normalized)

    referenced_evidence_ids = set()
    for point in matched:
        for evidence_id in point["evidence_ids"]:
            linked = evidence_by_id.get(evidence_id)
            if not linked or linked["rubric_point_id"] != point["rubric_point_id"]:
                _fail_evidence("matched point evidence link is invalid", request_id)
            referenced_evidence_ids.add(evidence_id)
    evidence = [item for item in evidence if item["evidence_id"] in referenced_evidence_ids]
    return evidence


def _validate_evidence_identity(item, index, request_id):
    expected = {"evidence_id", "rubric_point_id", "text_excerpt", "location", "confidence"}
    if not isinstance(item, dict) or set(item) != expected:
        _fail_evidence(f"evidence[{index}] is invalid", request_id)
    if not isinstance(item["evidence_id"], str) or not item["evidence_id"].strip():
        _fail_evidence("evidence id must be non-empty", request_id)
    if not isinstance(item["rubric_point_id"], str) or not item["rubric_point_id"].strip():
        _fail_evidence("evidence rubric point id must be non-empty", request_id)


def _validate_evidence_excerpt(item, request):
    request_id = request["request_id"]
    if item["location"] != "answer_text":
        _fail_evidence("evidence must reference answer_text", request_id)
    if not isinstance(item["text_excerpt"], str) or not item["text_excerpt"].strip():
        _fail_evidence("evidence excerpt must be non-empty", request_id)
    _number_evidence(item["confidence"], "evidence confidence", request_id, 0, 1)
    excerpt = normalize_evidence_text(item["text_excerpt"])
    if not excerpt or excerpt not in normalize_evidence_text(request["answer_text"]):
        _fail_evidence("evidence excerpt does not occur in the answer", request_id)


def _model_risk_flags(raw, request, telemetry):
    request_id = request["request_id"]

    risk_flags = []
    for flag in _model_array(raw, "risk_flags", request_id, 20):
        mapped = MODEL_RISK_FLAG_MAP.get(flag) if isinstance(flag, str) else None
        if not mapped:
            _fail_model("model emitted an unsupported risk flag", request_id)
        _append_unique(risk_flags, mapped)
    _append_unique(risk_flags, "score_needs_review")
    _append_unique(risk_flags, "human_review_required")
    if request["ocr_confidence"] < OCR_REVIEW_THRESHOLD:
        _append_unique(risk_flags, "ocr_low_confidence")
    if request["prompt_guard"]["suspected_injection"]:
        _append_unique(risk_flags, "prompt_injection_suspected")
    if telemetry.get("repair_attempted"):
        _append_unique(risk_flags, "schema_repaired")
    return risk_flags


def _review_feedback(request, matched, missing):
    uses_chinese = any("\u3400" <= character <= "\u9fff" for character in request["question_text"])
    matched_labels = [point["label"] for point in matched]
    missing_labels = [point["label"] for point in missing]
    if uses_chinese:
        feedback = f"已识别采分点：{'、'.join(matched_labels) or '无'}；待教师核查或补充：{'、'.join(missing_labels) or '无'}。最终结果以教师复核为准。"
        teacher_note = "模型置信度尚未校准；当前结果仅作影子建议，教师必须复核。"
    else:
        feedback = f"Recognized rubric points: {', '.join(matched_labels) or 'none'}. Review or complete: {', '.join(missing_labels) or 'none'}. The teacher makes the final decision."
        teacher_note = "Model confidence is not calibrated. This shadow suggestion requires teacher review."

    return feedback, teacher_note


def _validate_response_fields(validator, suggestion, request_id, model_fields):
    # 只有模型提供的内容才可能通过重发修复。若诊断或服务字段也有错，不能按首个错误决定再次付费。
    invalid_content = False
    for violation in validator.iter_errors(suggestion):
        if not violation.path or violation.path[0] not in model_fields:
            raise InvalidServiceResponse(request_id)
        invalid_content = True
    if invalid_content:
        _fail_model("suggestion fields are invalid", request_id)


def validate_suggestion(suggestion, request, *, schemas=None):
    request_id = request["request_id"]
    validator = (schemas if schemas is not None else bundled_schemas())["v1/response"]
    _validate_response_fields(validator, suggestion, request_id, {"matched_points", "missing_points", "evidence"})
    if suggestion["request_id"] != request_id:
        _fail_model("suggestion request id mismatch", request_id)
    if suggestion.get("rubric_version") != request["rubric_version"] or suggestion.get("prompt_version") != request["prompt_version"]:
        _fail_model("suggestion version mismatch", request_id)
    score = sum(point["score"] for point in suggestion["matched_points"])
    if not math.isclose(score, suggestion["suggested_score"], abs_tol=1e-6):
        _fail_model("suggested score was not code-recomputed", request_id)
    if score > request["max_score"]:
        _fail_model("suggested score exceeds max score", request_id)


def _model_array(raw, field, request_id, maximum):
    value = raw.get(field)
    if not isinstance(value, list) or len(value) > maximum:
        _fail_model(f"{field} must be a bounded array", request_id)
    return value


def _number_model(value, field, request_id, minimum, maximum):
    if not _is_number(value) or value < minimum or value > maximum:
        _fail_model(f"{field} is outside its allowed range", request_id)


def _number_evidence(value, field, request_id, minimum, maximum):
    if not _is_number(value) or value < minimum or value > maximum:
        _fail_evidence(f"{field} is outside its allowed range", request_id)


def _fail_model(message, request_id):
    raise AgentError("model_output_invalid", message, status=502, request_id=request_id)


def _fail_evidence(message, request_id):
    raise AgentError("evidence_verification_failed", message, status=502, request_id=request_id)


def _append_unique(values, value):
    if value not in values:
        values.append(value)

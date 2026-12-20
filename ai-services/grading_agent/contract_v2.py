import base64
import hashlib
import json
import math
import re

from edugrade_worker_runtime.images import open_image_header, open_safe_image

from .contract import (
    _exact_fields,
    _fail,
    _fail_evidence,
    _fail_model,
    _is_number,
    _request_id,
    _validate_response_fields,
    validate_rubric_binding,
)
from .contract_v2_math import (
    _BBOX_FIELDS,
    validate_math_evidence,
)
from .errors import AgentError
from .grading_schemas import bundled_schemas

SCHEMA_VERSION = "grading-agent-v2"
MAX_MEDIA_BYTES = 5 * 1024 * 1024
MAX_MEDIA_PIXELS = 12_000_000
MAX_REFERENCE_MEDIA_PIXELS = 4_000_000
MAX_MEDIA_BASE64_LENGTH = 4 * ((MAX_MEDIA_BYTES + 2) // 3)
MAX_BBOX_AREA = 0.9
BBOX_SCALE = 1_000_000

_PNG_SIGNATURE = b"\x89PNG\r\n\x1a\n"
_SHA256 = re.compile(r"^[a-f0-9]{64}$")
_INTERNAL_ID = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$")
_MEDIA_FIELDS = {
    "kind",
    "encoding",
    "media_type",
    "sha256",
    "byte_size",
    "width_pixels",
    "height_pixels",
    "normalized_bbox",
    "binding_hash",
    "data_base64",
}
_FORBIDDEN_FIELDS = {
    "tenant_id",
    "school_id",
    "student_id",
    "student_name",
    "student_no",
    "class_id",
    "exam_id",
    "submission_id",
    "final_score",
    "published_score",
    "original_filename",
    "bucket",
    "storage_key",
    "url",
}


def _bbox_units(bbox, request_id):
    _exact_fields(bbox, _BBOX_FIELDS, "media_evidence.normalized_bbox", request_id)
    values = (bbox["x"], bbox["y"], bbox["width"], bbox["height"])
    if any(not _is_number(value) for value in values):
        _fail("media_evidence.normalized_bbox values must be finite numbers", request_id)
    x, y, width, height = values
    if x < 0 or y < 0 or width <= 0 or height <= 0 or x + width > 1 or y + height > 1:
        _fail("media_evidence.normalized_bbox must stay within its source page", request_id)
    if width * height >= MAX_BBOX_AREA:
        _fail("whole-page or near-whole-page media evidence is forbidden", request_id)
    # 跨语言绑定统一使用百万分之一页尺寸的整数单位，避免浮点格式差异改变摘要。
    units = tuple(round(value * BBOX_SCALE) for value in values)
    if any(not math.isclose(value, unit / BBOX_SCALE, abs_tol=1e-12) for value, unit in zip(values, units)):
        _fail("media_evidence.normalized_bbox supports at most six decimal places", request_id)
    return units


def compute_media_binding_hash(request):
    """Return the cross-runtime binding for one attested answer crop."""

    media = request["media_evidence"]
    units = _bbox_units(media["normalized_bbox"], request.get("request_id", ""))
    parts = (
        SCHEMA_VERSION,
        request["request_id"],
        request["question_id"],
        request["answer_segment_id"],
        media["sha256"],
        *(str(value) for value in units),
    )
    # 每段以 UTF-8 字节长度定界，避免字段拼接产生歧义。
    material = "".join(f"{len(part.encode('utf-8'))}:{part}" for part in parts).encode("utf-8")
    return hashlib.sha256(material).hexdigest()


def compute_reference_media_binding_hash(request, media):
    """参考图绑定到同一作答、冻结清单和快照；UTF-8 字节长度与 Go 保持一致。"""
    manifest = request["reference_manifest"]
    parts = (
        SCHEMA_VERSION,
        request["request_id"],
        request["question_id"],
        request["answer_segment_id"],
        manifest["manifest_hash"],
        manifest["assessment_snapshot_id"],
        manifest["assessment_snapshot_hash"],
        media["media_id"],
        media["role"],
        str(media["ordinal"]),
        media["sha256"],
    )
    material = "".join(f"{len(part.encode('utf-8'))}:{part}" for part in parts).encode("utf-8")
    return hashlib.sha256(material).hexdigest()


def compute_request_binding_hash(request):
    """Bind the complete frozen image set, including the student crop."""
    parts = [SCHEMA_VERSION, request["request_id"], request["question_id"], request["answer_segment_id"], request["media_evidence"]["sha256"]]
    if "reference_manifest" in request:
        parts.append(request["reference_manifest"]["manifest_hash"])
        for media in request["reference_media"]:
            parts.append(compute_reference_media_binding_hash(request, media))
    material = "".join(f"{len(part.encode('utf-8'))}:{part}" for part in parts).encode("utf-8")
    return hashlib.sha256(material).hexdigest()


def _validate_media_metadata(media, request_id):
    _exact_fields(media, _MEDIA_FIELDS, "media_evidence", request_id)
    if media["kind"] != "answer_segment_crop":
        _fail("media_evidence.kind must be answer_segment_crop", request_id)
    if media["encoding"] != "base64":
        _fail("media_evidence.encoding must be base64", request_id)
    if media["media_type"] != "image/png":
        _fail("media_evidence.media_type must be image/png", request_id)
    if not isinstance(media["sha256"], str) or not _SHA256.fullmatch(media["sha256"]):
        _fail("media_evidence.sha256 must be lowercase hexadecimal SHA-256", request_id)
    if not isinstance(media["binding_hash"], str) or not _SHA256.fullmatch(media["binding_hash"]):
        _fail("media_evidence.binding_hash must be lowercase hexadecimal SHA-256", request_id)


def _validate_media_dimensions(media, request_id):
    byte_size = media["byte_size"]
    width = media["width_pixels"]
    height = media["height_pixels"]
    if isinstance(byte_size, bool) or not isinstance(byte_size, int) or not 1 <= byte_size <= MAX_MEDIA_BYTES:
        _fail("media_evidence.byte_size is outside the approved limit", request_id)
    if (
        isinstance(width, bool)
        or isinstance(height, bool)
        or not isinstance(width, int)
        or not isinstance(height, int)
        or width <= 0
        or height <= 0
        or width * height > MAX_MEDIA_PIXELS
    ):
        _fail("media_evidence dimensions are invalid or too large", request_id)


def _validate_media_content(media, request):
    request_id = request.get("request_id", "")
    if (
        not isinstance(media["data_base64"], str)
        or not media["data_base64"]
        or len(media["data_base64"]) > MAX_MEDIA_BASE64_LENGTH
    ):
        _fail("media_evidence.data_base64 must be non-empty and bounded", request_id)
    try:
        decoded = base64.b64decode(media["data_base64"], validate=True)
    except ValueError as exc:
        raise AgentError(
            "invalid_request",
            "media_evidence.data_base64 is not valid base64",
            status=400,
            request_id=request_id,
        ) from exc
    if len(decoded) != media["byte_size"]:
        _fail("media_evidence.byte_size does not match decoded content", request_id)
    if (len(decoded) < 24 or not decoded.startswith(_PNG_SIGNATURE)
            or decoded[8:12] != b"\x00\x00\x00\x0d" or decoded[12:16] != b"IHDR"):
        _fail("media_evidence content is not a PNG", request_id)
    decoded_width = int.from_bytes(decoded[16:20], "big")
    decoded_height = int.from_bytes(decoded[20:24], "big")
    if (decoded_width, decoded_height) != (media["width_pixels"], media["height_pixels"]):
        _fail("media_evidence dimensions do not match decoded PNG", request_id)
    if decoded_width * decoded_height > MAX_MEDIA_PIXELS:
        _fail("decoded PNG exceeds the pixel limit", request_id)
    if hashlib.sha256(decoded).hexdigest() != media["sha256"]:
        _fail("media_evidence.sha256 does not match decoded content", request_id)
    if compute_media_binding_hash(request) != media["binding_hash"]:
        _fail("media_evidence.binding_hash does not match this request", request_id)


def validate_reference_media(media, request, index):
    request_id = request.get("request_id", "")
    expected = {"media_id", "role", "ordinal", "binding_hash", "encoding", "media_type", "sha256", "byte_size", "width_pixels", "height_pixels", "data_base64"}
    _exact_fields(media, expected, f"reference_media[{index}]", request_id)
    if not isinstance(media["media_id"], str) or not _INTERNAL_ID.fullmatch(media["media_id"]):
        _fail("reference_media.media_id is invalid", request_id)
    if not isinstance(media["role"], str) or media["role"] not in {"question_diagram", "reference_solution"}:
        _fail("reference_media.role is unsupported", request_id)
    if isinstance(media["ordinal"], bool) or not isinstance(media["ordinal"], int) or not 1 <= media["ordinal"] <= 4:
        _fail("reference_media.ordinal is invalid", request_id)
    if media["encoding"] != "base64" or media["media_type"] != "image/png":
        _fail("reference_media must use base64 PNG images", request_id)
    if not isinstance(media["sha256"], str) or not _SHA256.fullmatch(media["sha256"]):
        _fail("reference_media.sha256 must be lowercase hexadecimal SHA-256", request_id)
    if not isinstance(media["binding_hash"], str) or not _SHA256.fullmatch(media["binding_hash"]):
        _fail("reference_media.binding_hash must be lowercase hexadecimal SHA-256", request_id)
    if isinstance(media["byte_size"], bool) or not isinstance(media["byte_size"], int) or not 1 <= media["byte_size"] <= MAX_MEDIA_BYTES:
        _fail("reference_media.byte_size is outside the approved limit", request_id)
    if any(isinstance(media[key], bool) or not isinstance(media[key], int) or media[key] <= 0 for key in ("width_pixels", "height_pixels")):
        _fail("reference_media dimensions are invalid", request_id)
    if media["width_pixels"] * media["height_pixels"] > MAX_REFERENCE_MEDIA_PIXELS or media["byte_size"] > 1024 * 1024:
        _fail("reference_media dimensions are too large", request_id)
    data = media["data_base64"]
    if not isinstance(data, str) or not data or len(data) > MAX_MEDIA_BASE64_LENGTH:
        _fail("reference_media.data_base64 must be non-empty and bounded", request_id)
    try:
        decoded = base64.b64decode(data, validate=True)
    except ValueError as exc:
        raise AgentError("invalid_request", "reference_media.data_base64 is not valid base64", status=400, request_id=request_id) from exc
    if len(decoded) != media["byte_size"]:
        _fail("reference_media.byte_size does not match decoded content", request_id)
    if len(decoded) < 24 or not decoded.startswith(_PNG_SIGNATURE) or decoded[12:16] != b"IHDR":
        _fail("reference_media content is not a PNG", request_id)
    width = int.from_bytes(decoded[16:20], "big")
    height = int.from_bytes(decoded[20:24], "big")
    if (width, height) != (media["width_pixels"], media["height_pixels"]):
        _fail("reference_media dimensions do not match decoded PNG", request_id)
    # Pillow 的 verify 允许缺失 IEND 的 CRC；服务端裁图必须包含完整结束块。
    if not decoded.endswith(b"\x00\x00\x00\x00IEND\xaeB`\x82"):
        _fail("reference_media PNG is damaged", request_id)
    try:
        # verify 核对块校验和后，另开输入流解码像素，因为 verify 会使原输入流不可再解码。
        with open_image_header(decoded, max_pixels=MAX_REFERENCE_MEDIA_PIXELS) as img:
            img.verify()
        with open_safe_image(decoded, max_pixels=MAX_REFERENCE_MEDIA_PIXELS):
            pass
    except (OSError, ValueError, SyntaxError) as exc:
        raise AgentError("invalid_request", "reference_media PNG is damaged", status=400, request_id=request_id) from exc
    if hashlib.sha256(decoded).hexdigest() != media["sha256"]:
        _fail("reference_media.sha256 does not match decoded content", request_id)
    if compute_reference_media_binding_hash(request, media) != media["binding_hash"]:
        _fail("reference_media.binding_hash does not match this request", request_id)


def validate_reference_materials(request, request_id):
    """Validate the new material-input-v1 shape without changing legacy v2."""
    features = request.get("required_features")
    fields = {"required_features", "reference_manifest", "reference_media", "request_binding_hash", "math_wrapper_hash", "execution_permit"}
    present = fields & set(request)
    if not present:
        return False
    if present != fields:
        _fail("material-input-v1 requires required_features, reference_manifest, and reference_media together", request_id)
    if features != ["material-input-v1"]:
        _fail("required_features is unsupported", request_id)
    manifest = request["reference_manifest"]
    _exact_fields(manifest, {"mode", "manifest_hash", "assessment_snapshot_id", "assessment_snapshot_hash", "required_media_ids"}, "reference_manifest", request_id)
    if manifest["mode"] != "reference_images" or not isinstance(manifest["manifest_hash"], str) or not _SHA256.fullmatch(manifest["manifest_hash"]):
        _fail("reference_manifest identity is invalid", request_id)
    if not isinstance(manifest["assessment_snapshot_id"], str) or not _INTERNAL_ID.fullmatch(manifest["assessment_snapshot_id"]):
        _fail("reference_manifest.assessment_snapshot_id is invalid", request_id)
    if not isinstance(manifest["assessment_snapshot_hash"], str) or not _SHA256.fullmatch(manifest["assessment_snapshot_hash"]):
        _fail("reference_manifest.assessment_snapshot_hash is invalid", request_id)
    media_ids = manifest["required_media_ids"]
    if not isinstance(media_ids, list) or not 1 <= len(media_ids) <= 4 :
        _fail("reference_manifest.required_media_ids must contain one to four unique images", request_id)
    if any(not isinstance(value, str) or not _INTERNAL_ID.fullmatch(value) for value in media_ids) or len(media_ids) != len(set(media_ids)):
        _fail("reference_manifest.required_media_ids contains an invalid image", request_id)
    media = request["reference_media"]
    if not isinstance(media, list) or len(media) != len(media_ids) or len(media) > 4:
        _fail("reference_media must contain exactly the required images", request_id)
    permit = request["execution_permit"]
    _exact_fields(permit, {"run_id", "execution_attempt_id", "permit_id", "credential"}, "execution_permit", request_id)
    for key in ("run_id", "execution_attempt_id", "permit_id"):
        if not isinstance(permit[key], str) or not _INTERNAL_ID.fullmatch(permit[key]):
            _fail("execution_permit identity is invalid", request_id)
    if not isinstance(permit["credential"], str) or not re.fullmatch(r"[a-f0-9-]{36}:[a-f0-9]{64}", permit["credential"]):
        _fail("execution_permit credential is invalid", request_id)
    if not isinstance(request["math_wrapper_hash"], str) or not _SHA256.fullmatch(request["math_wrapper_hash"]):
        _fail("math_wrapper_hash is invalid", request_id)
    seen = set()
    role_counts = {"question_diagram": 0, "reference_solution": 0}
    for index, item in enumerate(media):
        validate_reference_media(item, request, index)
        if item["media_id"] in seen or item["media_id"] != media_ids[index] or item["ordinal"] != index+1:
            _fail("reference_media IDs do not match required_media_ids", request_id)
        seen.add(item["media_id"])
        role_counts[item["role"]] += 1
    if seen != set(media_ids) or any(count > 2 for count in role_counts.values()):
        _fail("reference_media role or identity limits are invalid", request_id)
    if [item["media_id"] for item in sorted(media, key=lambda value: value["ordinal"])] != media_ids:
        _fail("reference_media order must match required_media_ids", request_id)
    if sum(item["byte_size"] for item in [request["media_evidence"], *media]) > MAX_MEDIA_BYTES or sum(item["width_pixels"] * item["height_pixels"] for item in [request["media_evidence"], *media]) > MAX_MEDIA_PIXELS:
        _fail("complete image set exceeds the approved resource limit", request_id)
    if request["reference_manifest"]["assessment_snapshot_id"] != request["math_evidence"]["exam_question_snapshot_id"]:
        _fail("reference material snapshot does not match student math evidence", request_id)
    if request["request_binding_hash"] != compute_request_binding_hash(request):
        _fail("request_binding_hash does not match this request", request_id)
    return True


def validate_request_v2(payload, *, schemas=None):
    if not isinstance(payload, dict):
        _fail("request body must be an object")
    request_id = _request_id(payload)
    if _FORBIDDEN_FIELDS.intersection(payload):
        _fail("request contains forbidden identity, storage, or final-grade fields", request_id)

    # 图像先核对大小和来源页范围。即使 Base64 同时损坏，也先报尺寸或整页违规。
    media = payload.get("media_evidence")
    _validate_media_metadata(media, request_id)
    _validate_media_dimensions(media, request_id)
    _bbox_units(media["normalized_bbox"], request_id)
    validator = (schemas if schemas is not None else bundled_schemas())["v2/request"]
    problem = next(validator.iter_errors(payload), None)
    if problem is not None:
        # 只返回固定诊断。JSON Schema 的错误原文可能包含图片、作答或一次性许可。
        path = tuple(problem.absolute_path)
        if path == ("media_evidence", "data_base64"):
            _fail("media_evidence.data_base64 is not valid base64", request_id)
        if path[:2] == ("reference_context", "solution_steps") and path[-1] == "step_no":
            _fail("reference_context.solution_steps.step_no is invalid", request_id)
        _fail("request fields are invalid", request_id)
    for field in ("request_id", "question_id", "answer_segment_id"):
        if not _INTERNAL_ID.fullmatch(payload[field]):
            _fail(f"{field} must be a bounded internal identifier", request_id)

    validate_rubric_binding(payload, request_id)
    _validate_media_content(media, payload)
    validate_math_evidence(payload["math_evidence"], request_id)
    validate_reference_materials(payload, request_id)
    if "reference_context" in payload:
        validate_reference_context(payload["reference_context"], request_id)
    return payload


def validate_reference_context(reference, request_id):
    # 答案字段允许不同的 JSON 类型，还要限制序列化长度并核对是否确有教师提供的内容。
    if not _SHA256.fullmatch(reference["snapshot_hash"]):
        _fail("reference_context.snapshot_hash must be a lowercase SHA-256", request_id)
    if len(json.dumps(reference["standard_answer"], ensure_ascii=False)) > 20_000:
        _fail("reference_context.standard_answer is too long", request_id)
    if any(len(json.dumps(item, ensure_ascii=False)) > 4_000 for item in reference["equivalent_answers"]):
        _fail("reference_context.equivalent_answers is invalid", request_id)
    if reference["standard_answer"] is None and not reference["solution_text"].strip() and not reference["solution_steps"]:
        _fail("reference_context has no authored answer or solution", request_id)
    # 子题答案是已冻结原文的拆分结果。编号连续才接受，不能用它补造缺失的子题。
    for index, part in enumerate(reference.get("answer_parts", [])):
        if part["part_no"] != index + 1:
            _fail("reference_context.answer_parts.part_no is invalid", request_id)
        if not part["answer_text"].strip():
            _fail("reference_context.answer_parts.answer_text is invalid", request_id)


def _validate_crop_bbox(bbox, request_id):
    _exact_fields(bbox, _BBOX_FIELDS, "answer_crop.normalized_bbox", request_id)
    values = (bbox["x"], bbox["y"], bbox["width"], bbox["height"])
    if any(not _is_number(value) for value in values):
        _fail_evidence("answer_crop bbox values must be finite numbers", request_id)
    x, y, width, height = values
    if x < 0 or y < 0 or width <= 0 or height <= 0 or x + width > 1 or y + height > 1:
        _fail_evidence("answer_crop bbox must stay within the crop", request_id)


# 历史参考图许可把这个入口的源文本纳入摘要。字段校验放在绑定检查中，入口保持原字节。
def validate_response_v2(suggestion, request):
    """Validate a score-free semantic mapping returned by the model."""

    request_id = request["request_id"]
    _validate_response_binding(suggestion, request)
    _validate_response_risks(suggestion, request_id)
    _validate_criterion_candidates(suggestion["criterion_candidates"], request)
    return suggestion


def _validate_v2_fields(suggestion, request_id, schemas):
    _validate_response_fields(
        schemas["v2/response"], suggestion, request_id,
        {"criterion_candidates", "alternative_solution_candidate", "risk_flags"},
    )


def validate_runtime_response_v2(suggestion, request, schemas):
    # 独立部署可以指定更严格的契约。写入成功回执前就要检查，不能等到 HTTP 返回时才发现不兼容。
    if schemas is not bundled_schemas():
        _validate_v2_fields(suggestion, request["request_id"], schemas)
    return validate_response_v2(suggestion, request)


def _validate_response_binding(suggestion, request):
    request_id = request["request_id"]
    _validate_v2_fields(suggestion, request_id, bundled_schemas())
    has_materials = "required_features" in request
    if any((field in suggestion) != has_materials for field in ("accepted_features", "manifest_hash", "request_binding_hash")):
        _fail_model("suggestion material fields do not match request", request_id)
    if suggestion["request_id"] != request_id:
        _fail_model("suggestion contract binding mismatch", request_id)
    if suggestion["rubric_version"] != request["rubric_version"] or suggestion["prompt_version"] != request["prompt_version"]:
        _fail_model("suggestion version mismatch", request_id)
    if has_materials:
        if suggestion["accepted_features"] != ["material-input-v1"]:
            _fail_model("suggestion accepted_features does not acknowledge material-input-v1", request_id)
        if suggestion["manifest_hash"] != request["reference_manifest"]["manifest_hash"]:
            _fail_model("suggestion manifest hash mismatch", request_id)
        if suggestion["request_binding_hash"] != compute_request_binding_hash(request):
            _fail_model("suggestion request binding hash is invalid", request_id)


def _validate_response_risks(suggestion, request_id):
    if suggestion["alternative_solution_candidate"] and "alternative_solution_candidate" not in suggestion["risk_flags"]:
        _fail_model("alternative solution candidate must carry its risk flag", request_id)


def _validate_criterion_candidates(candidates, request):
    request_id = request["request_id"]
    rubric_points = {point["id"] for point in request["rubric"]["points"]}
    known_evidence = {step["id"] for step in request["math_evidence"]["steps"]} | {formula["id"] for formula in request["math_evidence"]["formulas"]}
    seen = set()
    for candidate in candidates:
        point_id = candidate["rubric_point_id"]
        if point_id not in rubric_points or point_id in seen:
            _fail_model("criterion candidate is unknown or duplicated", request_id)
        seen.add(point_id)
        if not candidate["reason_code"].strip():
            _fail_model("criterion candidate reason is empty", request_id)
        ids = candidate["evidence_ids"]
        if len(ids) != len(set(ids)) or not set(ids).issubset(known_evidence):
            _fail_evidence("criterion candidate evidence link is invalid", request_id)
        if candidate["status"] in {"supported", "contradicted"} and not ids:
            _fail_evidence("supported or contradicted candidate requires evidence", request_id)

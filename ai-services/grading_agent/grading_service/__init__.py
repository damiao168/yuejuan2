"""主观评分的版本、请求大小和重放规则。各版本共享同一进程内的应用实例。"""

from ..errors import AgentError

GRADE_V2_PATH = "/grading/grade-v2"
GRADE_IMAGE_PATH = "/grading/grade-image-v3"
OBSERVE_IMAGE_PATH = "/grading/observe-image-v3"
PROBE_IMAGE_PATH = "/grading/probe-image-v3"

IMAGE_ROUTES = frozenset({GRADE_IMAGE_PATH, OBSERVE_IMAGE_PATH, PROBE_IMAGE_PATH})
_CONTRACT = {
    "/grading/grade": "v1/", GRADE_V2_PATH: "v2/", GRADE_IMAGE_PATH: "v3/",
    OBSERVE_IMAGE_PATH: "v3/observe.", PROBE_IMAGE_PATH: "v3/probe.",
}
POST_ROUTES = frozenset(_CONTRACT)
GET_ROUTES = frozenset({"/grading/capabilities", "/grading/prompts/current"})


def schema_version(path):
    # 授权和读包失败时也要按路由返回对应版本的错误。
    if path in IMAGE_ROUTES:
        return "grading-image-v3"
    if path == GRADE_V2_PATH:
        return "grading-agent-v2"
    return "grading-agent-v1"


def max_request_bytes(path, default):
    return 8 * 1024 * 1024 if path == GRADE_V2_PATH or path in IMAGE_ROUTES else default


def metadata(application, path):
    if path == "/grading/prompts/current":
        return {"prompt": application.prompt_snapshot()}
    if path != "/grading/capabilities":
        raise AgentError("invalid_request", "route not found", status=404)
    from ..material_runtime import math_wrapper_hash

    settings = application.settings
    return {
        "features": [],
        "math_wrapper_hash": math_wrapper_hash(settings.prompt_version),
        "max_reference_images": 0,
        "adapter": settings.adapter_type,
        "provider": settings.provider_key,
        "deployment": settings.deployment_key,
        "region": settings.deployment_region,
    }


def execute(application, path, payload, headers, schemas):
    if path not in POST_ROUTES:
        raise AgentError("invalid_request", "route not found", status=404)
    contract = _CONTRACT[path]
    request_id = payload.get("request_id", "") if isinstance(payload, dict) else ""
    if not isinstance(request_id, str) or not 8 <= len(request_id) <= 128:
        request_id = ""
    # v3 内部允许传入已经拆分的观察对象。正式入口必须先验证完整信封，不能先向模型探测能力。
    if path in IMAGE_ROUTES and not schemas[contract + "request"].is_valid(payload):
        raise AgentError("invalid_request", "image request fields are invalid", status=400, request_id=request_id)
    # 阅卷路由必须保留幂等键；试卷解析和评分细则草稿不共用这条重放边界。
    idempotency_key = headers.get("Idempotency-Key", "").strip()
    if not idempotency_key:
        raise AgentError(
            "invalid_request",
            "Idempotency-Key header is required",
            status=400,
            request_id=request_id,
        )
    if path == PROBE_IMAGE_PATH:
        suggestion, replayed = application.image_v3.probe(payload, idempotency_key)
    elif path in {GRADE_IMAGE_PATH, OBSERVE_IMAGE_PATH}:
        suggestion, replayed = application.image_v3.execute(
            payload, idempotency_key, "observe" if path == OBSERVE_IMAGE_PATH else "grade")
    elif path == GRADE_V2_PATH:
        suggestion, replayed = application.grade_v2(
            payload,
            idempotency_key,
            body_size=int(headers.get("Content-Length", "0")),
            content_encoding=headers.get("Content-Encoding", ""),
        )
    else:
        suggestion, replayed = application.grade(payload, idempotency_key)
    # 回执可能由同一部署中的旧进程生成。交付前再核对本次身份和当前响应契约，不回显出错的内容。
    if (not isinstance(suggestion, dict) or suggestion.get("request_id") != request_id
            or not schemas[contract + "response"].is_valid(suggestion)):
        raise AgentError("model_output_invalid", "grading response does not match the request contract",
                         status=502, request_id=request_id)
    return suggestion, replayed

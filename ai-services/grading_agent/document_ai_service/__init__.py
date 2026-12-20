"""文档进程负责试卷、答题卡和 OCR，不接收主观评分请求。"""

from ..answer_sheet_page_order import AnswerSheetPageOrderAnalyzer
from ..choice_grid import ObjectiveGridAnalyzer
from ..errors import AgentError
from ..managed_model import paper_model
from ..math_rubric_draft import MathRubricDraftGenerator
from ..ocr_vision import MAX_REQUEST_BYTES as MAX_OCR_VISION_REQUEST_BYTES
from ..ocr_vision import recognize_ocr_vision
from ..paper_parser import PaperParser
from ..template_analysis import TemplateAnalyzer
from ..template_analysis_model import prepare_template_model
from ..template_matching import TemplateMatcher

PAPER_PARSE_PATH = "/paper/parse"
PAPER_RUBRIC_DRAFT_PATH = "/paper/rubric-draft"
OCR_VISION_PATH = "/internal/ocr-vision"
ANSWER_SHEET_ANALYZE_PATH = "/answer-sheet/analyze"
ANSWER_SHEET_MATCH_PATH = "/answer-sheet/match"
ANSWER_SHEET_OBJECTIVE_GRID_PATH = "/answer-sheet/objective-grid"
ANSWER_SHEET_PAGE_ORDER_PATH = "/answer-sheet/page-order"
POST_ROUTES = frozenset({
    PAPER_PARSE_PATH, PAPER_RUBRIC_DRAFT_PATH, OCR_VISION_PATH, ANSWER_SHEET_ANALYZE_PATH,
    ANSWER_SHEET_MATCH_PATH, ANSWER_SHEET_OBJECTIVE_GRID_PATH, ANSWER_SHEET_PAGE_ORDER_PATH,
})


def max_request_bytes(path, default):
    if path == OCR_VISION_PATH:
        return MAX_OCR_VISION_REQUEST_BYTES
    if path == ANSWER_SHEET_PAGE_ORDER_PATH:
        return 20 * 1024 * 1024
    if path == ANSWER_SHEET_OBJECTIVE_GRID_PATH:
        return 12 * 1024 * 1024
    if path == PAPER_RUBRIC_DRAFT_PATH:
        return min(default, 2 * 1024 * 1024)
    return max(default, 48 * 1024 * 1024)


def prepare_parser(application, payload):
    # 模型选择可能拒绝请求，必须在流式响应发出 200 前完成。
    return PaperParser(paper_model(application, payload, require_visual_api=True))


def execute(application, path, payload):
    if path == OCR_VISION_PATH:
        return recognize_ocr_vision(application.settings, payload)
    if path == ANSWER_SHEET_PAGE_ORDER_PATH:
        model = None
        if isinstance(payload, dict) and payload.get("managed_model") is not None:
            model = prepare_template_model(paper_model(application, payload))
        return AnswerSheetPageOrderAnalyzer(model).analyze(payload)
    if path == ANSWER_SHEET_OBJECTIVE_GRID_PATH:
        # 此入口只解析人工指定大框的实测小格，不能借用聊天或评分模型推断题号映射。
        return ObjectiveGridAnalyzer().analyze(payload)
    if path == ANSWER_SHEET_MATCH_PATH:
        return TemplateMatcher().match(payload)
    if path == ANSWER_SHEET_ANALYZE_PATH:
        # 未配置文档模型时仍可返回几何候选；不借用评分模型冒充语义分析成功。
        model = None
        if isinstance(payload, dict):
            if payload.get("managed_model") is not None:
                model = prepare_template_model(paper_model(application, payload))
            else:
                payload.pop("managed_model", None)
        return TemplateAnalyzer(model, api_ocr_only=True).analyze(payload)
    if path == PAPER_PARSE_PATH:
        return prepare_parser(application, payload).parse(payload)
    if path == PAPER_RUBRIC_DRAFT_PATH:
        return _math_rubric_draft(application, payload)
    raise AgentError("invalid_request", "route not found", status=404)


def _math_rubric_draft(application, payload):
    request_id = payload.get("request_id", "") if isinstance(payload, dict) else ""
    if not isinstance(payload, dict) or set(payload) - {
        "request_id", "subject", "question_candidate", "answer_candidate", "solution_candidate", "managed_model",
        "question_reference"
    } or payload.get("subject") not in {"数学", "mathematics"}:
        raise AgentError("invalid_request", "math rubric draft request is invalid", status=400, request_id=request_id)
    if not isinstance(request_id, str) or not 8 <= len(request_id) <= 128:
        raise AgentError("invalid_request", "request_id is invalid", status=400)
    return MathRubricDraftGenerator(paper_model(application, payload)).generate(
        request_id,
        payload.get("question_candidate"),
        payload.get("answer_candidate"),
        payload.get("solution_candidate"),
        question_reference=payload.get("question_reference"),
    )

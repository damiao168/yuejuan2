"""数学 OCR 证据的结构与坐标校验，不参与模型采分点映射决策。"""

import math

from .contract import _exact_fields, _fail, _is_number

_BBOX_FIELDS = {"x", "y", "width", "height"}


def validate_math_evidence(evidence, request_id):
    # 字段、枚举及数组上限已由 v2 契约检查。最低质量分和跨集合身份只能根据当前请求核对。
    if not evidence["artifact_id"].strip() or not evidence["exam_question_snapshot_id"].strip():
        _fail("math_evidence identity is invalid", request_id)
    quality = evidence["quality"]
    minimum = min(value for key, value in quality.items() if key != "critical")
    if not math.isclose(quality["critical"], minimum, abs_tol=1e-9):
        _fail("math_evidence.quality.critical must be the minimum dimension", request_id)

    # 步骤和公式共用身份集合，不能把一个编号解释成两种证据。
    known = set()
    for step in evidence["steps"]:
        if not step["id"].strip() or step["id"] in known:
            _fail("math_evidence step identity is invalid", request_id)
        known.add(step["id"])
    for formula in evidence["formulas"]:
        if not formula["id"].strip() or formula["id"] in known:
            _fail("math_evidence formula identity or status is invalid", request_id)
        known.add(formula["id"])
        _validate_formula_bbox(formula["bbox"], request_id)
    return known


def _validate_formula_bbox(bbox, request_id):
    # 公式坐标相对答案裁图，允许占满裁图及像素相除的小数；整页媒体摘要限制仍由 _bbox_units 执行。
    _exact_fields(bbox, _BBOX_FIELDS, "math_evidence.formula.bbox", request_id)
    values = (bbox["x"], bbox["y"], bbox["width"], bbox["height"])
    if any(not _is_number(value) for value in values):
        _fail("math_evidence.formula.bbox values must be finite numbers", request_id)
    x, y, width, height = values
    if x < 0 or y < 0 or width <= 0 or height <= 0 or x + width > 1 or y + height > 1:
        _fail("math_evidence.formula.bbox must stay within the answer crop", request_id)

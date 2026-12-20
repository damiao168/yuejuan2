"""保留历史参考图许可使用的请求布局指纹。"""

import hashlib
import inspect

from .question_context import QUESTION_CONTEXT_PROMPT_VERSION


def math_wrapper_hash(prompt_version=None):
    from .app_v2 import (
        math_candidate_messages,
        math_candidate_prefix_messages,
        math_candidate_schema,
    )
    from .contract_v2 import validate_reference_materials, validate_response_v2
    # 按部署版本重建原有布局指纹，保持历史记录可核对。
    prefix = prompt_version == QUESTION_CONTEXT_PROMPT_VERSION
    layout = math_candidate_prefix_messages if prefix else math_candidate_messages
    sources = ["math-material-wrapper-v2-prefix" if prefix else "math-material-wrapper-v1", *(inspect.getsource(f) for f in (
        layout, math_candidate_schema, validate_reference_materials, validate_response_v2
    ))]
    return hashlib.sha256("\n".join(sources).encode("utf-8")).hexdigest()

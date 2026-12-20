# 由 scripts/sync-grading-contracts.mjs 生成，来源 contracts/grading-agent/taxonomy.json。
SUBJECTS = frozenset((
    "chinese",
    "mathematics",
    "english",
    "physics",
    "chemistry",
    "biology",
    "history",
    "ethics_politics",
    "geography",
))
MODEL_RISK_FLAG_MAP = {
    "OCR_LOW_CONFIDENCE": "ocr_low_confidence",
    "OCR_TEXT_EMPTY_REVIEW_REQUIRED": "ocr_text_empty_review_required",
    "AMBIGUOUS_ANSWER": "ambiguous_answer",
    "INSUFFICIENT_EVIDENCE": "insufficient_evidence",
    "POSSIBLE_OFF_TOPIC": "possible_off_topic",
    "SCORE_NEEDS_REVIEW": "score_needs_review",
    "SCHEMA_REPAIRED": "schema_repaired",
    "PROMPT_INJECTION_SUSPECTED": "prompt_injection_suspected",
    "HUMAN_REVIEW_REQUIRED": "human_review_required",
}
V1_RISK_FLAGS = frozenset(MODEL_RISK_FLAG_MAP.values())
V2_RISK_FLAGS = frozenset((
    "alternative_solution_candidate",
    "schema_repaired",
    "prompt_injection_suspected",
    "human_review_required",
))

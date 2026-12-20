import { normalizeText } from "../evidenceVerifier.js";
import { RISK_FLAGS, validateGradingOutput } from "../schemas/gradingSchema.js";

// 历史模型报告的输出校验保留为纯函数回归入口。
export class LocalModelError extends Error {
  constructor(message, code, cause) {
    super(message, { cause });
    this.name = "LocalModelError";
    this.code = code;
  }
}

function hasExactFields(value, fields) {
  const actual = Object.keys(value);
  return actual.length === fields.length && actual.every((field) => fields.includes(field));
}

function validateLocalOutputFields(raw) {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    throw new LocalModelError("local model output must be an object", "INVALID_OUTPUT");
  }
  const expectedFields = new Set([
    "suggested_score", "confidence", "matched_points", "missing_points", "deductions", "evidence",
    "risk_flags", "needs_human_review", "student_feedback", "teacher_note"
  ]);
  const actualFields = Object.keys(raw);
  if (actualFields.length !== expectedFields.size || actualFields.some((field) => !expectedFields.has(field))) {
    throw new LocalModelError("local model output fields did not match the governed schema", "SCHEMA_INVALID");
  }
  for (const field of ["matched_points", "missing_points", "deductions", "evidence", "risk_flags"]) {
    if (!Array.isArray(raw[field])) throw new LocalModelError(`local model ${field} must be an array`, "SCHEMA_INVALID");
  }
  if (raw.deductions.length !== 0) {
    throw new LocalModelError("local model deductions are disabled for this profile", "SCHEMA_INVALID");
  }
  if (typeof raw.needs_human_review !== "boolean" || typeof raw.student_feedback !== "string" ||
      raw.student_feedback.trim().length === 0 || typeof raw.teacher_note !== "string" ||
      raw.teacher_note.trim().length === 0) {
    throw new LocalModelError("local model governance fields were invalid", "SCHEMA_INVALID");
  }
  if (!Number.isFinite(raw.suggested_score) ||
      !Number.isFinite(raw.confidence) || raw.confidence < 0 || raw.confidence > 1) {
    throw new LocalModelError("local model score or confidence was outside the allowed range", "SCHEMA_INVALID");
  }
}

function validateLocalMatchedPoint(point, rubricPoints, classified) {
  if (!point || typeof point !== "object" || Array.isArray(point) ||
      !hasExactFields(point, ["rubric_point_id", "score", "evidence_ids"])) {
    throw new LocalModelError("local model matched point must be an object", "SCHEMA_INVALID");
  }
  const rubricPoint = rubricPoints.get(point.rubric_point_id);
  if (!rubricPoint) throw new LocalModelError("local model referenced an unknown rubric point", "UNKNOWN_RUBRIC_POINT");
  if (classified.has(point.rubric_point_id)) throw new LocalModelError("local model classified a rubric point more than once", "DUPLICATE_RUBRIC_POINT");
  if (!Number.isFinite(point.score) || point.score < 0 || point.score > rubricPoint.score) {
    throw new LocalModelError("local model point score exceeded its rubric allowance", "POINT_SCORE_OUT_OF_RANGE");
  }
  if (!Array.isArray(point.evidence_ids) || point.evidence_ids.length === 0) {
    throw new LocalModelError("matched rubric point lacked evidence links", "EVIDENCE_LINK_MISSING");
  }
  if (point.evidence_ids.some((id) => typeof id !== "string" || id.trim().length === 0) ||
      new Set(point.evidence_ids).size !== point.evidence_ids.length) {
    throw new LocalModelError("matched rubric point contained invalid evidence links", "EVIDENCE_LINK_INVALID");
  }
  classified.add(point.rubric_point_id);
  return rubricPoint;
}

function collectLocalMatchedPoints(raw, rubricPoints, classified, normalizedAnswer, missingPoints, rejectedEvidenceIds) {
  const matchedPoints = [];
  for (const point of raw.matched_points) {
    const rubricPoint = validateLocalMatchedPoint(point, rubricPoints, classified);
    // 严格别名未命中时将模型命中降为缺失，并移除关联证据后再计算建议分。
    if (rubricPoint.match_policy === "strict_alias") {
      const strictMatch = (rubricPoint.aliases ?? []).some((alias) => {
        const normalizedAlias = normalizeText(alias);
        return normalizedAlias.length > 0 && normalizedAnswer.includes(normalizedAlias);
      });
      if (!strictMatch) {
        missingPoints.push({ rubric_point_id: point.rubric_point_id, reason: "strict_alias_not_found" });
        for (const evidenceId of point.evidence_ids) rejectedEvidenceIds.add(evidenceId);
        continue;
      }
    }
    matchedPoints.push({ ...point });
  }
  return matchedPoints;
}

function collectLocalMissingPoints(raw, rubricPoints, classified, missingPoints) {
  for (const point of raw.missing_points) {
    if (!point || typeof point !== "object" || Array.isArray(point) ||
        !hasExactFields(point, ["rubric_point_id", "reason"]) ||
        typeof point.reason !== "string" || point.reason.trim().length === 0) {
      throw new LocalModelError("local model missing point was invalid", "SCHEMA_INVALID");
    }
    if (!rubricPoints.has(point.rubric_point_id)) throw new LocalModelError("local model referenced an unknown missing point", "UNKNOWN_RUBRIC_POINT");
    if (classified.has(point.rubric_point_id)) throw new LocalModelError("local model classified a rubric point more than once", "DUPLICATE_RUBRIC_POINT");
    classified.add(point.rubric_point_id);
    missingPoints.push({ ...point });
  }
}

function collectLocalEvidence(raw, rejectedEvidenceIds, matchedPoints) {
  // 先检查全部证据形状，再移除被严格别名降级的证据，不能靠过滤隐藏畸形输出。
  if (raw.evidence.some((item) => !item || typeof item !== "object" || Array.isArray(item) ||
      !hasExactFields(item, ["evidence_id", "rubric_point_id", "text_excerpt", "location", "confidence"]))) {
    throw new LocalModelError("local model evidence must contain objects", "SCHEMA_INVALID");
  }
  const evidence = raw.evidence.filter((item) => !rejectedEvidenceIds.has(item.evidence_id));
  const evidenceById = new Map();
  for (const item of evidence) {
    if (evidenceById.has(item.evidence_id)) throw new LocalModelError("local model emitted duplicate evidence ids", "DUPLICATE_EVIDENCE");
    evidenceById.set(item.evidence_id, item);
  }
  for (const point of matchedPoints) {
    for (const evidenceId of point.evidence_ids) {
      const linked = evidenceById.get(evidenceId);
      if (!linked || linked.rubric_point_id !== point.rubric_point_id) {
        throw new LocalModelError("matched point evidence link was invalid", "INVALID_EVIDENCE_LINK");
      }
    }
  }
  return evidence;
}

export function normalizeLocalModelOutput(raw, input, modelVersion) {
  validateLocalOutputFields(raw);
  const rubricPoints = new Map(input.rubric.points.map((point) => [point.id, point]));
  // 命中与缺失共用归类集合；严格别名降级后也不能再次归类同一量规点。
  const classified = new Set();
  const missingPoints = [];
  const rejectedEvidenceIds = new Set();
  const normalizedAnswer = normalizeText(input.answer_text);
  const matchedPoints = collectLocalMatchedPoints(raw, rubricPoints, classified, normalizedAnswer, missingPoints, rejectedEvidenceIds);
  collectLocalMissingPoints(raw, rubricPoints, classified, missingPoints);
  if (classified.size !== rubricPoints.size) {
    throw new LocalModelError("local model did not classify every rubric point", "INCOMPLETE_RUBRIC_CLASSIFICATION");
  }
  const evidence = collectLocalEvidence(raw, rejectedEvidenceIds, matchedPoints);

  // 建议分由保留的采分点重算；模型自报分数与未校准置信度不能直接作为试点评分依据。
  const score = matchedPoints.reduce((total, point) => total + point.score, 0);
  const riskFlags = [...new Set([...(raw.risk_flags ?? []), "SCORE_NEEDS_REVIEW", "HUMAN_REVIEW_REQUIRED"])];
  const usesChinese = /[\u3400-\u9fff]/u.test(input.question_text);
  const pointDescription = (point) => rubricPoints.get(point.rubric_point_id)?.description ?? point.rubric_point_id;
  const matchedLabels = matchedPoints.map(pointDescription);
  const missingLabels = missingPoints.map(pointDescription);
  const studentFeedback = usesChinese
    ? `已识别采分点：${matchedLabels.join("、") || "无"}；待教师核查或补充：${missingLabels.join("、") || "无"}。最终结果以教师复核为准。`
    : `Recognized rubric points: ${matchedLabels.join(", ") || "none"}. Review or complete: ${missingLabels.join(", ") || "none"}. The teacher makes the final decision.`;
  const output = {
    request_id: input.request_id,
    suggested_score: Math.max(0, Math.min(score, input.max_score)),
    max_score: input.max_score,
    confidence: 0,
    matched_points: matchedPoints,
    missing_points: missingPoints,
    deductions: [],
    evidence,
    risk_flags: riskFlags,
    needs_human_review: true,
    student_feedback: studentFeedback,
    teacher_note: "Local model confidence is not calibrated. Teacher review is mandatory under local-pilot-v1.",
    model_version: modelVersion,
    prompt_version: input.prompt_version,
    rubric_version: input.rubric_version,
    mock: false
  };
  const validation = validateGradingOutput(output, input);
  if (!validation.valid) {
    throw new LocalModelError(`local model output failed schema validation: ${validation.errors.join("; ")}`, "SCHEMA_INVALID");
  }
  return output;
}

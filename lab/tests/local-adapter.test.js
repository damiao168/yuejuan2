import test from "node:test";
import assert from "node:assert/strict";
import { normalizeLocalModelOutput } from "../src/adapters/historicalOutputValidation.js";
import { validateGradingOutput } from "../src/schemas/gradingSchema.js";
import { baseInput } from "./helpers.js";

function successfulRawOutput(overrides = {}) {
  return {
    // 故意给出越界总分，验证适配器按得分点重算，而不是照信模型总分。
    suggested_score: 99,
    confidence: 0.7,
    matched_points: [
      { rubric_point_id: "p1", score: 1, evidence_ids: ["ev-p1"] },
      { rubric_point_id: "p2", score: 1, evidence_ids: ["ev-p2"] }
    ],
    missing_points: [],
    deductions: [],
    evidence: [
      { evidence_id: "ev-p1", rubric_point_id: "p1", text_excerpt: "2x=6", location: "answer_text", confidence: 0.9 },
      { evidence_id: "ev-p2", rubric_point_id: "p2", text_excerpt: "x=3", location: "answer_text", confidence: 0.9 }
    ],
    risk_flags: [],
    needs_human_review: false,
    student_feedback: "The required steps are present.",
    teacher_note: "Review the cited steps.",
    ...overrides
  };
}

function normalize(raw, input = baseInput({ synthetic: true, prompt_version: "prompt-local-structured-v1" })) {
  return normalizeLocalModelOutput(raw, input, "historical-local-model");
}

test("historical output normalization recomputes score and forces teacher review", () => {
  const input = baseInput({ synthetic: true, prompt_version: "prompt-local-structured-v1" });
  const output = normalize(successfulRawOutput(), input);
  assert.equal(output.suggested_score, 2);
  assert.equal(output.mock, false);
  assert.equal(output.confidence, 0);
  assert.equal(output.needs_human_review, true);
  assert.ok(output.risk_flags.includes("HUMAN_REVIEW_REQUIRED"));
  assert.ok(output.risk_flags.includes("SCORE_NEEDS_REVIEW"));
  assert.match(output.teacher_note, /review is mandatory/);
  assert.equal(validateGradingOutput(output, input).valid, true);
});

test("historical output normalization rejects point scores above rubric allowance", () => {
  const raw = successfulRawOutput();
  raw.matched_points[0].score = 2;
  assert.throws(() => normalize(raw), { code: "POINT_SCORE_OUT_OF_RANGE" });
});

test("historical output normalization rejects incomplete rubric classification", () => {
  const raw = successfulRawOutput({ matched_points: [], missing_points: [{ rubric_point_id: "p1", reason: "missing" }], evidence: [] });
  assert.throws(() => normalize(raw), { code: "INCOMPLETE_RUBRIC_CLASSIFICATION" });
});

test("historical output normalization rejects malformed arrays through the governed schema", () => {
  const raw = successfulRawOutput({ matched_points: {} });
  assert.throws(
    () => normalize(raw),
    { code: "SCHEMA_INVALID" }
  );
});

test("historical output normalization rejects missing-point reasons and model deductions", () => {
  const missingReason = successfulRawOutput({
    matched_points: [{ rubric_point_id: "p1", score: 1, evidence_ids: ["ev-p1"] }],
    missing_points: [{ rubric_point_id: "p2" }],
    evidence: [{ evidence_id: "ev-p1", rubric_point_id: "p1", text_excerpt: "2x=6", location: "answer_text", confidence: 0.9 }]
  });
  assert.throws(
    () => normalize(missingReason),
    { code: "SCHEMA_INVALID" }
  );

  assert.throws(
    () => normalize(successfulRawOutput({ deductions: [{ reason: "invented" }] })),
    { code: "SCHEMA_INVALID" }
  );
});

test("strict alias policy downgrades a semantically wrong numeric result", () => {
  const input = baseInput({
    synthetic: true,
    answer_text: "2x=6, but x=4",
    prompt_version: "prompt-local-structured-v2",
    rubric: {
      ...baseInput().rubric,
      points: [
        { ...baseInput().rubric.points[0], match_policy: "strict_alias" },
        { ...baseInput().rubric.points[1], match_policy: "strict_alias" }
      ]
    }
  });
  const raw = successfulRawOutput({
    evidence: [
      { evidence_id: "ev-p1", rubric_point_id: "p1", text_excerpt: "2x=6", location: "answer_text", confidence: 0.9 },
      { evidence_id: "ev-p2", rubric_point_id: "p2", text_excerpt: "x=4", location: "answer_text", confidence: 0.9 }
    ]
  });
  const output = normalize(raw, input);
  assert.equal(output.suggested_score, 1);
  assert.deepEqual(output.matched_points.map((point) => point.rubric_point_id), ["p1"]);
  assert.deepEqual(output.missing_points.map((point) => point.rubric_point_id), ["p2"]);
  assert.equal(output.evidence.some((item) => item.rubric_point_id === "p2"), false);
});

test("student feedback language is owned by code", () => {
  const input = baseInput({ synthetic: true, question_text: "说明方程的解。", prompt_version: "prompt-local-structured-v2" });
  const output = normalize(successfulRawOutput({ student_feedback: "Wrong language" }), input);
  assert.match(output.student_feedback, /教师复核/);
  assert.doesNotMatch(output.student_feedback, /Wrong language/);
  assert.doesNotMatch(output.student_feedback, /none/);
  assert.match(output.student_feedback, /uses equation/);
});

test("strict aliases preserve negative signs and always keep human review", () => {
  const input = baseInput({ synthetic: true, answer_text: "v=3 m/s", prompt_version: "prompt-local-structured-v2" });
  input.rubric.points[0] = { ...input.rubric.points[0], match_policy: "strict_alias", aliases: ["v=-3 m/s"] };
  const raw = successfulRawOutput({
    matched_points: [{ rubric_point_id: "p1", score: 1, evidence_ids: ["ev-p1"] }],
    missing_points: [{ rubric_point_id: "p2", reason: "not present" }],
    evidence: [{ evidence_id: "ev-p1", rubric_point_id: "p1", text_excerpt: "v=-3 m/s", location: "answer_text", confidence: 0.9 }],
  });
  const rejected = normalize(raw, input);
  assert.equal(rejected.suggested_score, 0);
  assert.deepEqual(rejected.matched_points, []);
  assert.deepEqual(rejected.evidence, []);
  assert.equal(rejected.needs_human_review, true);

  const accepted = normalize(raw, { ...input, answer_text: "Ｖ＝－３ ｍ／ｓ" });
  assert.equal(accepted.suggested_score, 1);
  assert.equal(accepted.needs_human_review, true);
});

package evidence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/paper"
)

type PostgresStore struct {
	db *sql.DB
}

func NewPostgresStore(db *sql.DB) *PostgresStore {
	return &PostgresStore{db: db}
}

func (s *PostgresStore) LoadContext(ctx context.Context, tenantID string, gradeID string) (Context, error) {
	if !db.IsCanonicalUUID(gradeID) {
		return Context{}, ErrNotFound
	}
	// 查询同时带租户和成绩删除状态，避免验证任务跨租户读取已删除的答卷或评分依据。
	// 文本 v1 按原答案主键点查。旧版本号可能是任意文本，只转换与 UUID 输出完全一致的写法。
	// 两条分支互斥，原答案缺失时交给人工核验，只有其他协议才读取最新答案。
	row := s.db.QueryRowContext(ctx, `
SELECT
  g.id::text, g.tenant_id::text, g.answer_segment_id::text, g.question_id::text, g.question_no, g.question_type,
  g.suggested_score::float8, g.max_score::float8, g.matched_points, g.missing_points, g.evidence, g.risk_flags,
  g.needs_human_review, g.status,
  seg.bbox,
  COALESCE(ans.answer_text, ''), ans.confidence::float8,
  COALESCE(qr.id::text, ''), COALESCE(qr.question_id::text, ''), COALESCE(qr.version, ''),
  COALESCE(qr.status, ''), COALESCE(qr.max_score::float8, 0), COALESCE(qr.points, '[]'::jsonb),
  COALESCE(qr.deductions, '[]'::jsonb), COALESCE(qr.examples, '[]'::jsonb),
  COALESCE(sr.input_protocol = 'grading-image-v3' OR g.raw_output->>'schema_version' = 'grading-image-v3', false),
  CASE WHEN sr.input_protocol = 'grading-image-v3' AND iv.id IS NOT NULL
    AND sr.answer_segment_id = g.answer_segment_id AND sr.question_id = g.question_id
    AND sr.answer_version = g.answer_version AND sr.input_version_id::text = g.answer_version
    AND sr.exam_question_snapshot_id = g.exam_question_snapshot_id
    AND sr.request_id = g.adapter_request_id AND sr.model_version = g.model_version
    AND sr.prompt_version = g.prompt_version AND sr.rubric_version = g.rubric_version
  THEN sr.image_context_json END,
  COALESCE(iv.id::text, ''), COALESCE(iv.crop_sha256, ''), COALESCE(sr.exam_question_snapshot_id::text, ''),
  g.adapter_request_id, g.model_version, g.prompt_version, g.rubric_version,
  CASE WHEN sr.input_protocol = 'grading-image-v3' THEN g.raw_output END,
  proof.text_v1,
  COALESCE(proof.text_v1 AND ans.id IS NOT NULL AND qr.version_count = 1 AND sr.id IS NOT NULL
    AND sr.answer_segment_id = g.answer_segment_id AND sr.question_id = g.question_id
    AND sr.answer_version = g.answer_version AND sr.exam_question_snapshot_id IS NOT DISTINCT FROM g.exam_question_snapshot_id
    AND sr.request_id = g.adapter_request_id AND sr.model_version = g.model_version
    AND sr.prompt_version = g.prompt_version AND sr.rubric_version = g.rubric_version, false)
FROM ai_grade g
JOIN answer_segment seg ON seg.tenant_id = g.tenant_id AND seg.id = g.answer_segment_id
LEFT JOIN subjective_grading_run sr ON sr.tenant_id = g.tenant_id AND sr.id = g.subjective_grading_run_id
CROSS JOIN LATERAL (
  SELECT g.grader_type = 'llm_subjective' AND NOT g.mock AND
    COALESCE(g.raw_output->>'schema_version', '') = 'grading-agent-v1' AS text_v1
) proof
LEFT JOIN answer_input_version iv ON iv.tenant_id = sr.tenant_id AND iv.id = sr.input_version_id
  AND iv.submission_id = seg.submission_id
  AND iv.members_json @> jsonb_build_array(jsonb_build_object('answer_segment_id', g.answer_segment_id::text, 'question_id', g.question_id::text))
LEFT JOIN LATERAL (
  SELECT id, answer_text, confidence
  FROM answer_segment_answer
  WHERE proof.text_v1 AND tenant_id = seg.tenant_id AND answer_segment_id = seg.id AND deleted_at IS NULL
    AND id = CASE
      WHEN g.answer_version COLLATE "C" ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
      THEN g.answer_version::uuid
    END
  UNION ALL
  (
    SELECT id, answer_text, confidence
    FROM answer_segment_answer
    WHERE NOT proof.text_v1 AND tenant_id = seg.tenant_id AND answer_segment_id = seg.id AND deleted_at IS NULL
    ORDER BY created_at DESC, id DESC
    LIMIT 1
  )
) ans ON true
LEFT JOIN LATERAL (
  SELECT qr.id, qr.question_id, qr.status, qr.max_score, qr.points, qr.deductions, qr.examples,
    version.version, count(*) OVER () AS version_count
  FROM question_rubric qr
  JOIN rubric_version version ON version.tenant_id = qr.tenant_id AND version.id = qr.rubric_version_id
    AND version.question_id = qr.question_id
  WHERE qr.tenant_id = g.tenant_id AND qr.question_id = g.question_id AND qr.deleted_at IS NULL
    AND (NOT proof.text_v1 OR (
      version.version = g.rubric_version AND version.deleted_at IS NULL AND qr.created_at <= sr.created_at
    ))
  ORDER BY qr.created_at DESC, qr.id DESC
  LIMIT 1
) qr ON true
WHERE g.tenant_id = $1 AND g.id = $2::uuid AND g.deleted_at IS NULL AND seg.deleted_at IS NULL
`, tenantID, gradeID)
	var out Context
	var matchedRaw, missingRaw, evidenceRaw, risksRaw, segmentBBoxRaw []byte
	var answerConfidence sql.NullFloat64
	var rubric paper.Rubric
	var pointsRaw, deductionsRaw, examplesRaw []byte
	var imageContextRaw, imageOutputRaw []byte
	var inputID, cropHash, snapshotID string
	var image frozenImageEvidence
	if err := row.Scan(
		&out.Grade.ID,
		&out.Grade.TenantID,
		&out.Grade.AnswerSegmentID,
		&out.Grade.QuestionID,
		&out.Grade.QuestionNo,
		&out.Grade.QuestionType,
		&out.Grade.SuggestedScore,
		&out.Grade.MaxScore,
		&matchedRaw,
		&missingRaw,
		&evidenceRaw,
		&risksRaw,
		&out.Grade.NeedsHumanReview,
		&out.Grade.Status,
		&segmentBBoxRaw,
		&out.AnswerText,
		&answerConfidence,
		&rubric.ID,
		&rubric.QuestionID,
		&rubric.Version,
		&rubric.Status,
		&rubric.MaxScore,
		&pointsRaw,
		&deductionsRaw,
		&examplesRaw,
		&out.imageGrade,
		&imageContextRaw,
		&inputID,
		&cropHash,
		&snapshotID,
		&image.grade.AdapterRequestID,
		&image.grade.ModelVersion,
		&image.grade.PromptVersion,
		&image.grade.RubricVersion,
		&imageOutputRaw,
		&out.textGradeV1,
		&out.textBound,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Context{}, ErrNotFound
		}
		return Context{}, err
	}
	matchedErr := json.Unmarshal(matchedRaw, &out.Grade.MatchedPoints)
	missingErr := json.Unmarshal(missingRaw, &out.Grade.MissingPoints)
	evidenceErr := json.Unmarshal(evidenceRaw, &out.Grade.Evidence)
	// 图像核验从不可变的运行和输入版本读取。分组裁剪可绑定多个成员，不能只用
	// answer_input_version.answer_segment_id 过滤，否则会丢掉同一裁剪的非首位题目。
	if out.imageGrade && matchedErr == nil && missingErr == nil && evidenceErr == nil &&
		json.Unmarshal(imageContextRaw, &image.context) == nil && json.Unmarshal(imageOutputRaw, &image.grade.RawOutput) == nil &&
		inputID != "" && inputID == image.context.InputVersionID && cropHash != "" && cropHash == image.context.CropSHA256 &&
		snapshotID != "" && snapshotID == image.context.AssessmentSnapshot.ID {
		image.grade.AnswerSegmentID, image.grade.QuestionID = out.Grade.AnswerSegmentID, out.Grade.QuestionID
		image.grade.Status, image.grade.SuggestedScore, image.grade.MaxScore = out.Grade.Status, out.Grade.SuggestedScore, out.Grade.MaxScore
		image.grade.MatchedPoints, image.grade.MissingPoints, image.grade.Evidence = out.Grade.MatchedPoints, out.Grade.MissingPoints, out.Grade.Evidence
		out.frozenImage = &image
	}
	_ = json.Unmarshal(risksRaw, &out.Grade.RiskFlags)
	_ = json.Unmarshal(segmentBBoxRaw, &out.AnswerSegmentBBox)
	if answerConfidence.Valid {
		value := answerConfidence.Float64
		out.OCRConfidence = &value
	}
	pointsErr := json.Unmarshal(pointsRaw, &rubric.Points)
	// 已知文本协议只核验当时绑定的答卷和单一量规版本；任何一项缺失都交给人工。
	out.textBound = out.textBound && pointsErr == nil && len(rubric.Points) > 0 &&
		matchedErr == nil && missingErr == nil && evidenceErr == nil
	_ = json.Unmarshal(deductionsRaw, &rubric.Deductions)
	_ = json.Unmarshal(examplesRaw, &rubric.Examples)
	out.Rubric = rubric
	return out, nil
}

func (s *PostgresStore) CreateJob(ctx context.Context, tenantID string, actorID string, gradeID string, result VerificationResult) (AgentJob, error) {
	// 验证结果作为审计快照落库；状态只由结果决定，后续人工处理不改变原始 AI 成绩。
	raw, _ := json.Marshal(result)
	row := s.db.QueryRowContext(ctx, `
INSERT INTO agent_job (tenant_id, job_type, target_type, target_id, status, result, needs_human_review, created_by)
VALUES ($1, 'evidence_check', 'ai_grade', $2, $3, $4, $5, $6)
RETURNING id::text, tenant_id::text, job_type, target_type, target_id::text, status, result, needs_human_review, created_by::text, created_at
`, tenantID, gradeID, statusFromResult(result), raw, result.NeedsHumanReview, actorID)
	var out AgentJob
	var resultRaw []byte
	if err := row.Scan(
		&out.ID,
		&out.TenantID,
		&out.JobType,
		&out.TargetType,
		&out.TargetID,
		&out.Status,
		&resultRaw,
		&out.NeedsHumanReview,
		&out.CreatedBy,
		&out.CreatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AgentJob{}, ErrNotFound
		}
		return AgentJob{}, err
	}
	_ = json.Unmarshal(resultRaw, &out.Result)
	out.CreatedAt = out.CreatedAt.UTC()
	return out, nil
}

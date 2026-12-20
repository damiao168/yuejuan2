package grading

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/pagination"
	"edugrade-enterprise/services/api-gateway/internal/paper"

	"github.com/google/uuid"
)

type PostgresStore struct {
	db           *sql.DB
	recoveryConn *sql.Conn
}

func NewPostgresStore(db *sql.DB) *PostgresStore {
	return &PostgresStore{db: db}
}

func (s *PostgresStore) RecordAnswer(ctx context.Context, tenantID string, segmentID string, actorID string, input RecordAnswerInput) (SegmentAnswer, error) {
	input = normalizeAnswerInput(input)
	if err := validateAnswerInput(input); err != nil {
		return SegmentAnswer{}, err
	}
	if err := ensureSegmentExists(ctx, s.db, tenantID, segmentID); err != nil {
		return SegmentAnswer{}, err
	}
	payload, _ := json.Marshal(input.AnswerPayload)
	var confidence any
	if input.Confidence != nil {
		confidence = *input.Confidence
	}
	row := s.db.QueryRowContext(ctx, `
INSERT INTO answer_segment_answer (
  tenant_id, answer_segment_id, answer_text, answer_payload, source, confidence, recorded_by
)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING id::text, tenant_id::text, answer_segment_id::text, answer_text, answer_payload, source, confidence::float8, recorded_by::text, created_at
`, tenantID, segmentID, input.AnswerText, payload, input.Source, confidence, actorID)
	var out SegmentAnswer
	if err := scanAnswer(row, &out); err != nil {
		return SegmentAnswer{}, err
	}
	return out, nil
}

// LoadContext 使用最新记录的答案；若有已发布评分规则，其配置整体优先于答案键 tolerance，不逐字段合并。
func (s *PostgresStore) LoadContext(ctx context.Context, tenantID string, segmentID string) (Context, error) {
	if !isCanonicalSegmentID(segmentID) {
		return Context{}, ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, `
SELECT
  seg.id::text,
  to_jsonb(eqs),
  q.id::text, q.tenant_id::text, q.exam_id::text, COALESCE(q.exam_paper_id::text, ''),
  q.question_no, q.question_type, q.score::float8, COALESCE(q.stem, ''),
  q.knowledge_points, q.answer_area, q.sort_order, q.status,
  COALESCE(ak.id::text, ''), COALESCE(ak.answer_version, ''),
  COALESCE(ak.standard_answer, 'null'::jsonb),
  COALESCE(ak.equivalent_answers, '[]'::jsonb),
  COALESCE(sr.config, ak.tolerance, '{}'::jsonb),
  COALESCE(ans.id::text, ''), COALESCE(ans.answer_text, ''),
  COALESCE(ans.answer_payload, '{}'::jsonb), COALESCE(ans.source, ''),
  ans.confidence::float8, COALESCE(ans.recorded_by::text, ''), ans.created_at
FROM answer_segment seg
JOIN question q ON q.tenant_id = seg.tenant_id AND q.id = seg.question_id
JOIN exam_question_snapshot eqs ON eqs.tenant_id = q.tenant_id AND eqs.exam_id = q.exam_id AND eqs.question_id = q.id
LEFT JOIN LATERAL (
  SELECT id, answer_version, standard_answer, equivalent_answers, tolerance
  FROM question_answer_key
  WHERE tenant_id = q.tenant_id AND question_id = q.id AND deleted_at IS NULL
  ORDER BY created_at DESC
  LIMIT 1
) ak ON true
LEFT JOIN LATERAL (
  SELECT config
  FROM scoring_rule
  WHERE tenant_id = q.tenant_id AND question_id = q.id AND status = 'published' AND deleted_at IS NULL
  ORDER BY version DESC
  LIMIT 1
) sr ON true
LEFT JOIN LATERAL (
  SELECT id, answer_text, answer_payload, source, confidence, recorded_by, created_at
  FROM answer_segment_answer
  WHERE tenant_id = seg.tenant_id AND answer_segment_id = seg.id AND deleted_at IS NULL
  ORDER BY created_at DESC
  LIMIT 1
) ans ON true
WHERE seg.tenant_id = $1 AND seg.id = $2::uuid AND seg.deleted_at IS NULL
`, tenantID, segmentID)
	var segmentIDOut string
	var snapshotRaw []byte
	var result Context
	var question paper.Question
	var kpRaw, areaRaw []byte
	var keyID, keyVersion string
	var standardRaw, equivRaw, toleranceRaw []byte
	var answer SegmentAnswer
	var payloadRaw []byte
	var confidence sql.NullFloat64
	var answerCreated sql.NullTime
	if err := row.Scan(
		&segmentIDOut,
		&snapshotRaw,
		&question.ID,
		&question.TenantID,
		&question.ExamID,
		&question.ExamPaperID,
		&question.QuestionNo,
		&question.QuestionType,
		&question.Score,
		&question.Stem,
		&kpRaw,
		&areaRaw,
		&question.SortOrder,
		&question.Status,
		&keyID,
		&keyVersion,
		&standardRaw,
		&equivRaw,
		&toleranceRaw,
		&answer.ID,
		&answer.AnswerText,
		&payloadRaw,
		&answer.Source,
		&confidence,
		&answer.RecordedBy,
		&answerCreated,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Context{}, ErrNotFound
		}
		return Context{}, err
	}
	if err := json.Unmarshal(snapshotRaw, &result.AssessmentSnapshot); err != nil {
		return Context{}, err
	}
	if err := decodeJSONB(kpRaw, &question.KnowledgePoints, "question.knowledge_points"); err != nil {
		return Context{}, err
	}
	if err := decodeJSONB(areaRaw, &question.AnswerArea, "question.answer_area"); err != nil {
		return Context{}, err
	}
	if keyID == "" {
		return Context{}, ErrAnswerKeyMissing
	}
	answerKey := paper.AnswerKey{ID: keyID, QuestionID: question.ID, AnswerVersion: keyVersion}
	if err := decodeJSONB(standardRaw, &answerKey.StandardAnswer, "question_answer_key.standard_answer"); err != nil {
		return Context{}, err
	}
	if err := decodeJSONB(equivRaw, &answerKey.EquivalentAnswers, "question_answer_key.equivalent_answers"); err != nil {
		return Context{}, err
	}
	if err := decodeJSONB(toleranceRaw, &answerKey.Tolerance, "question_answer_key.tolerance"); err != nil {
		return Context{}, err
	}
	question.AnswerKey = &answerKey
	if answer.ID == "" {
		return Context{}, ErrAnswerMissing
	}
	answer.TenantID = tenantID
	answer.AnswerSegmentID = segmentIDOut
	answer.AnswerPayload = map[string]any{}
	if err := decodeJSONB(payloadRaw, &answer.AnswerPayload, "answer_segment_answer.answer_payload"); err != nil {
		return Context{}, err
	}
	if confidence.Valid {
		value := confidence.Float64
		answer.Confidence = &value
	}
	if answerCreated.Valid {
		answer.CreatedAt = answerCreated.Time.UTC()
	}
	result.SegmentID, result.Question, result.AnswerKey, result.Answer = segmentIDOut, question, answerKey, answer
	return result, nil
}

func (s *PostgresStore) CreateGrade(ctx context.Context, tenantID string, actorID string, grade Grade) (Grade, error) {
	if grade.AnswerSegmentID == "" || grade.QuestionID == "" {
		return Grade{}, ErrInvalidInput
	}
	matched, _ := json.Marshal(grade.MatchedPoints)
	missing, _ := json.Marshal(grade.MissingPoints)
	evidence, _ := json.Marshal(grade.Evidence)
	risks, _ := json.Marshal(grade.RiskFlags)
	raw, _ := json.Marshal(cloneMap(grade.RawOutput))
	row := s.db.QueryRowContext(ctx, `
INSERT INTO ai_grade (
  tenant_id, answer_segment_id, question_id, question_no, question_type, answer_version,
  grader_type, rule_version, suggested_score, max_score, confidence,
  matched_points, missing_points, evidence, risk_flags,
  needs_human_review, auto_pass, mock, raw_output, created_by
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, false, $18, $19)
RETURNING id::text, tenant_id::text, answer_segment_id::text, question_id::text, question_no, question_type,
  answer_version, grader_type, rule_version, suggested_score::float8, max_score::float8, confidence::float8,
  matched_points, missing_points, evidence, risk_flags, needs_human_review, auto_pass, mock, raw_output,
  created_by::text, created_at
`, tenantID, grade.AnswerSegmentID, grade.QuestionID, grade.QuestionNo, grade.QuestionType, grade.AnswerVersion,
		grade.GraderType, grade.RuleVersion, grade.SuggestedScore, grade.MaxScore, grade.Confidence,
		matched, missing, evidence, risks, grade.NeedsHumanReview, grade.AutoPass, raw, actorID)
	var out Grade
	if err := scanGrade(row, &out); err != nil {
		return Grade{}, err
	}
	return out, nil
}

func (s *PostgresStore) ListGrades(ctx context.Context, tenantID string, segmentID string, filter GradeListFilter) ([]Grade, error) {
	if err := ensureSegmentExists(ctx, s.db, tenantID, segmentID); err != nil {
		return nil, err
	}
	where := `WHERE tenant_id=$1 AND answer_segment_id=$2::uuid AND deleted_at IS NULL`
	var limit any
	if filter.Limit > 0 {
		limit = filter.Limit
	}
	args := []any{tenantID, segmentID, limit}
	// 创建时间相同的建议以 ID 定序；游标位置不能替代上面的租户和题块校验。
	if filter.ScoringRunItemID != "" {
		where += scoringPlanGradeSelection
		args = append(args, filter.ScoringRunItemID)
	} else if filter.After.ID != "" {
		id, err := uuid.Parse(filter.After.ID)
		if err != nil {
			return nil, pagination.ErrInvalidCursor
		}
		where += ` AND (created_at,id)<($4::timestamptz,$5::uuid)`
		args = append(args, filter.After.CreatedAt, id.String())
	}
	// 旧图像建议的教师依据从其运行时冻结上下文读取；不取当前可编辑量规，也不回写历史模型结果。
	// 先选定本页记录，再补齐冻结依据，避免给本页以外的建议读取模型运行内容。
	// 旧版本值可能是任意文本。仅接受当时写入的规范 UUID，避免其他写法误取运行时的冻结依据。
	rows, err := s.db.QueryContext(ctx, `
SELECT id::text, tenant_id::text, answer_segment_id::text, question_id::text, question_no, question_type,
  answer_version, grader_type, rule_version, suggested_score::float8, max_score::float8, confidence::float8,
  matched_points, missing_points, evidence, risk_flags, needs_human_review, auto_pass, mock,
  CASE WHEN raw_output->>'schema_version'='grading-image-v3' AND NOT (raw_output ? 'scoring_basis') THEN raw_output || COALESCE((
    SELECT jsonb_build_object('scoring_basis',jsonb_build_object(
      'standard_answer',r.image_context_json->'ReferenceContext'->'standard_answer',
      'solution_text',r.image_context_json->'ReferenceContext'->'solution_text',
      'rubric_points',r.image_context_json->'Rubric'->'points'),
      'model_version',ai_grade.model_version)
    FROM subjective_grading_run r
    WHERE r.tenant_id=ai_grade.tenant_id AND r.id=ai_grade.subjective_grading_run_id
      AND r.input_version_id=CASE
        WHEN ai_grade.answer_version COLLATE "C" ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
        THEN ai_grade.answer_version::uuid
      END AND r.deleted_at IS NULL
  ),'{}'::jsonb) ELSE raw_output END,
  created_by::text, created_at
FROM (
  SELECT * FROM ai_grade
  `+where+`
  ORDER BY created_at DESC,id DESC LIMIT $3::int
) AS ai_grade
ORDER BY ai_grade.created_at DESC,ai_grade.id DESC
`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Grade{}
	for rows.Next() {
		var grade Grade
		if err := scanGrade(rows, &grade); err != nil {
			return nil, err
		}
		out = append(out, grade)
	}
	return out, rows.Err()
}

// 任务锁定自己的运行、作答和题目快照。只读取该运行保存的 grade_id，同作答的重跑不能替代它。
// 共区裁图的输入挂在首个题块上，其他题块要按冻结成员中的题块和试题一起核对。
const scoringPlanGradeSelection = ` AND id=(
  SELECT grade.id
  FROM scoring_run_item item
  JOIN scoring_run plan ON plan.tenant_id=item.tenant_id AND plan.id=item.scoring_run_id AND plan.deleted_at IS NULL
  JOIN answer_segment seg ON seg.tenant_id=item.tenant_id AND seg.id=item.answer_segment_id
    AND seg.question_id=item.question_id AND seg.deleted_at IS NULL
  JOIN submission sub ON sub.tenant_id=seg.tenant_id AND sub.id=seg.submission_id
    AND sub.exam_id=plan.exam_id AND sub.deleted_at IS NULL
  JOIN answer_input_version iv ON iv.tenant_id=item.tenant_id AND iv.id=item.input_version_id
    AND iv.submission_id=sub.id
    AND ((iv.answer_scope='question' AND iv.answer_segment_id=seg.id)
      OR (iv.answer_scope='grading_group' AND iv.members_json @> jsonb_build_array(
        jsonb_build_object('answer_segment_id',seg.id,'question_id',item.question_id))))
  JOIN exam_question_snapshot snapshot ON snapshot.tenant_id=item.tenant_id AND snapshot.id=item.assessment_snapshot_id
    AND snapshot.exam_id=plan.exam_id AND snapshot.question_id=item.question_id
  JOIN subjective_grading_run run ON run.tenant_id=item.tenant_id AND run.id=item.subjective_run_id
    AND run.input_mode='image' AND run.input_protocol='grading-image-v3'
    AND run.status='succeeded' AND run.deleted_at IS NULL
    AND run.answer_segment_id=item.answer_segment_id AND run.question_id=item.question_id
    AND run.input_version_id=iv.id AND run.answer_version=iv.id::text AND run.exam_question_snapshot_id=snapshot.id
  JOIN ai_grade grade ON grade.tenant_id=run.tenant_id AND grade.id=run.grade_id
    AND grade.subjective_grading_run_id=run.id AND grade.status='succeeded' AND grade.deleted_at IS NULL
    AND grade.answer_segment_id=item.answer_segment_id AND grade.question_id=item.question_id
    AND grade.answer_version=run.answer_version AND grade.exam_question_snapshot_id=snapshot.id
    AND grade.raw_output->>'schema_version'='grading-image-v3'
    AND grade.raw_output->>'input_version_id'=iv.id::text
    AND grade.raw_output->>'assessment_snapshot_id'=snapshot.id::text
  WHERE item.tenant_id=$1::uuid AND item.answer_segment_id=$2::uuid AND item.id=$4::uuid AND item.route='image_ai'
)`

func ensureSegmentExists(ctx context.Context, db *sql.DB, tenantID string, segmentID string) error {
	if !isCanonicalSegmentID(segmentID) {
		return ErrNotFound
	}
	var exists int
	err := db.QueryRowContext(ctx, `
SELECT 1 FROM answer_segment WHERE tenant_id = $1 AND id = $2::uuid AND deleted_at IS NULL
`, tenantID, segmentID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// 保留原先文本比较的规范 ID 语义，并将 UUID 参数交给数据库索引。
func isCanonicalSegmentID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

type answerScanner interface {
	Scan(dest ...any) error
}

func scanAnswer(row answerScanner, out *SegmentAnswer) error {
	var payloadRaw []byte
	var confidence sql.NullFloat64
	if err := row.Scan(
		&out.ID,
		&out.TenantID,
		&out.AnswerSegmentID,
		&out.AnswerText,
		&payloadRaw,
		&out.Source,
		&confidence,
		&out.RecordedBy,
		&out.CreatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	out.AnswerPayload = map[string]any{}
	if err := decodeJSONB(payloadRaw, &out.AnswerPayload, "answer_segment_answer.answer_payload"); err != nil {
		return err
	}
	if confidence.Valid {
		value := confidence.Float64
		out.Confidence = &value
	}
	out.CreatedAt = out.CreatedAt.UTC()
	return nil
}

type gradeScanner interface {
	Scan(dest ...any) error
}

func scanGrade(row gradeScanner, out *Grade) error {
	var matchedRaw, missingRaw, evidenceRaw, risksRaw, rawOutput []byte
	if err := row.Scan(
		&out.ID,
		&out.TenantID,
		&out.AnswerSegmentID,
		&out.QuestionID,
		&out.QuestionNo,
		&out.QuestionType,
		&out.AnswerVersion,
		&out.GraderType,
		&out.RuleVersion,
		&out.SuggestedScore,
		&out.MaxScore,
		&out.Confidence,
		&matchedRaw,
		&missingRaw,
		&evidenceRaw,
		&risksRaw,
		&out.NeedsHumanReview,
		&out.AutoPass,
		&out.Mock,
		&rawOutput,
		&out.CreatedBy,
		&out.CreatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if err := decodeJSONB(matchedRaw, &out.MatchedPoints, "ai_grade.matched_points"); err != nil {
		return err
	}
	if err := decodeJSONB(missingRaw, &out.MissingPoints, "ai_grade.missing_points"); err != nil {
		return err
	}
	if err := decodeJSONB(evidenceRaw, &out.Evidence, "ai_grade.evidence"); err != nil {
		return err
	}
	if err := decodeJSONB(risksRaw, &out.RiskFlags, "ai_grade.risk_flags"); err != nil {
		return err
	}
	out.RawOutput = map[string]any{}
	if err := decodeJSONB(rawOutput, &out.RawOutput, "ai_grade.raw_output"); err != nil {
		return err
	}
	out.CreatedAt = out.CreatedAt.UTC()
	return nil
}

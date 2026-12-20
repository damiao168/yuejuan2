package gradingevaluation

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/pagination"

	"github.com/jackc/pgx/v5/pgconn"
)

type PostgresStore struct{ db *sql.DB }

func NewPostgresStore(db *sql.DB) *PostgresStore { return &PostgresStore{db: db} }

func (s *PostgresStore) CreateRun(ctx context.Context, tenantID, actorID string, input CreateRunInput) (Run, error) {
	if s.db == nil {
		return Run{}, ErrInvalidInput
	}
	row := s.db.QueryRowContext(ctx, `
INSERT INTO grading_evaluation_run(
 tenant_id,run_key,display_name,model_reference,prompt_version,rubric_version,dataset_reference,dataset_sha256,created_by
) VALUES($1::uuid,$2,$3,$4,$5,$6,$7,$8,NULLIF($9,'')::uuid)
RETURNING id::text,tenant_id::text,run_key,display_name,model_reference,prompt_version,rubric_version,dataset_reference,dataset_sha256,
          status,created_by::text,created_at,completed_at,invalidated_at,invalidation_reason`,
		tenantID, input.Key, input.DisplayName, input.ModelReference, input.PromptVersion, input.RubricVersion, input.DatasetReference, input.DatasetSHA256, actorID)
	item, err := scanRun(row)
	return item, mapStoreError(err)
}

func (s *PostgresStore) GetRun(ctx context.Context, tenantID, runID string) (Run, error) {
	if s.db == nil {
		return Run{}, ErrInvalidInput
	}
	row := s.db.QueryRowContext(ctx, `
SELECT run.id::text,run.tenant_id::text,run.run_key,run.display_name,run.model_reference,run.prompt_version,run.rubric_version,
       run.dataset_reference,run.dataset_sha256,run.status,run.created_by::text,run.created_at,run.completed_at,run.invalidated_at,run.invalidation_reason,
       (SELECT count(*) FROM grading_evaluation_observation obs WHERE obs.tenant_id=run.tenant_id AND obs.run_id=run.id)
       + (SELECT count(*) FROM grading_panel_evaluation_observation panel_obs WHERE panel_obs.tenant_id=run.tenant_id AND panel_obs.run_id=run.id)
FROM grading_evaluation_run run WHERE run.tenant_id=$1::uuid AND run.id=$2::uuid`, tenantID, runID)
	item, err := scanRunWithCount(row)
	return item, mapStoreError(err)
}

func (s *PostgresStore) ListRuns(ctx context.Context, tenantID string, filter RunFilter) ([]Run, error) {
	if s.db == nil {
		return nil, ErrInvalidInput
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT run.id::text,run.tenant_id::text,run.run_key,run.display_name,run.model_reference,run.prompt_version,run.rubric_version,
       run.dataset_reference,run.dataset_sha256,run.status,run.created_by::text,run.created_at,run.completed_at,run.invalidated_at,run.invalidation_reason,
       (SELECT count(*) FROM grading_evaluation_observation obs WHERE obs.tenant_id=run.tenant_id AND obs.run_id=run.id)
       + (SELECT count(*) FROM grading_panel_evaluation_observation panel_obs WHERE panel_obs.tenant_id=run.tenant_id AND panel_obs.run_id=run.id)
FROM grading_evaluation_run run WHERE run.tenant_id=$1::uuid ORDER BY run.created_at DESC,run.id DESC LIMIT $2`, tenantID, filter.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Run{}
	for rows.Next() {
		item, scanErr := scanRunWithCount(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *PostgresStore) AddObservation(ctx context.Context, tenantID, runID string, input AddObservationInput) (Observation, error) {
	if s.db == nil {
		return Observation{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Observation{}, err
	}
	defer tx.Rollback()
	// 与完成操作先锁同一父运行，再检查 draft；等锁后不能使用旧的草稿判断追加冻结观察。
	var status RunStatus
	if err = tx.QueryRowContext(ctx, `SELECT status FROM grading_evaluation_run WHERE tenant_id=$1::uuid AND id=$2::uuid FOR UPDATE`, tenantID, runID).Scan(&status); err != nil {
		return Observation{}, mapStoreError(err)
	}
	if status != RunDraft {
		return Observation{}, ErrStateConflict
	}
	row := tx.QueryRowContext(ctx, `
INSERT INTO grading_evaluation_observation(
 tenant_id,run_id,response_key,response_fingerprint,reference_kind,subject,archetype,ocr_quality,answer_length,rubric_complexity,
 reference_score,model_score,max_score,reference_score_band,page_match_correct,crop_iou,transcription_cer,formula_exact,
 rubric_criterion_agreement,error_source,needs_human_review,reference_reviewer_count,reference_adjudicated
) VALUES($1::uuid,$2::uuid,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23)
RETURNING id::text,run_id::text,response_key,response_fingerprint,reference_kind,subject,archetype,ocr_quality,answer_length,rubric_complexity,
          reference_score,model_score,max_score,reference_score_band,page_match_correct,crop_iou,transcription_cer,formula_exact,
          rubric_criterion_agreement,error_source,needs_human_review,reference_reviewer_count,reference_adjudicated,observed_at`,
		tenantID, runID, input.ResponseKey, input.ResponseFingerprint, input.ReferenceKind, input.Subject, input.Archetype,
		input.OCRQuality, input.AnswerLength, input.RubricComplexity, input.ReferenceScore, input.ModelScore, input.MaxScore, scoreBand(input.ReferenceScore, input.MaxScore),
		input.PageMatchCorrect, input.CropIoU, input.TranscriptionCER, input.FormulaExact, input.RubricAgreement, input.ErrorSource,
		input.NeedsHumanReview, input.ReferenceReviewers, input.ReferenceAdjudicated)
	item, err := scanObservation(row)
	if err != nil {
		return Observation{}, mapStoreError(err)
	}
	if err = tx.Commit(); err != nil {
		return Observation{}, mapStoreError(err)
	}
	return item, nil
}

func (s *PostgresStore) AddPanelObservation(ctx context.Context, tenantID, runID string, input PanelObservation) (PanelObservation, error) {
	if s.db == nil || !validPersistedPanelObservation(input) {
		return PanelObservation{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PanelObservation{}, err
	}
	defer tx.Rollback()
	var status RunStatus
	if err = tx.QueryRowContext(ctx, `SELECT status FROM grading_evaluation_run WHERE tenant_id=$1::uuid AND id=$2::uuid FOR UPDATE`, tenantID, runID).Scan(&status); err != nil {
		return PanelObservation{}, mapStoreError(err)
	}
	if status != RunDraft {
		return PanelObservation{}, ErrStateConflict
	}
	item, err := scanPanelObservation(tx.QueryRowContext(ctx, `
INSERT INTO grading_panel_evaluation_observation(
 tenant_id,run_id,response_key,response_fingerprint,education_stage,subject_code,archetype_code,
 reference_score,max_score,score_a,score_b,score_c,resolved_score,arbitration_triggered,
 resolution_source,human_escalated,reference_kind,reference_reviewer_count,reference_adjudicated,
 primary_a_cost_micros,primary_b_cost_micros,arbiter_cost_micros
) VALUES($1::uuid,$2::uuid,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22)
RETURNING id::text,run_id::text,response_key,response_fingerprint,education_stage,subject_code,archetype_code,
 reference_kind,reference_score,max_score,score_a,score_b,score_c,resolved_score,arbitration_triggered,
 resolution_source,human_escalated,reference_reviewer_count,reference_adjudicated,
 primary_a_cost_micros,primary_b_cost_micros,arbiter_cost_micros,observed_at`,
		tenantID, runID, input.ResponseKey, input.ResponseFingerprint, input.EducationStage, input.Subject, input.Archetype,
		input.ReferenceScore, input.MaxScore, input.ScoreA, input.ScoreB, input.ScoreC, input.ResolvedScore,
		input.ArbitrationTriggered, input.ResolutionSource, input.HumanEscalated, input.ReferenceKind,
		input.ReferenceReviewers, input.ReferenceAdjudicated, input.PrimaryACostMicros, input.PrimaryBCostMicros,
		input.ArbiterCostMicros))
	if err != nil {
		return PanelObservation{}, mapStoreError(err)
	}
	if err = tx.Commit(); err != nil {
		return PanelObservation{}, mapStoreError(err)
	}
	return item, nil
}

func (s *PostgresStore) ListPanelObservations(ctx context.Context, tenantID, runID string) ([]PanelObservation, error) {
	if s.db == nil {
		return nil, ErrInvalidInput
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id::text,run_id::text,response_key,response_fingerprint,education_stage,subject_code,archetype_code,
 reference_kind,reference_score,max_score,score_a,score_b,score_c,resolved_score,arbitration_triggered,
 resolution_source,human_escalated,reference_reviewer_count,reference_adjudicated,
 primary_a_cost_micros,primary_b_cost_micros,arbiter_cost_micros,observed_at
FROM grading_panel_evaluation_observation
WHERE tenant_id=$1::uuid AND run_id=$2::uuid ORDER BY observed_at,id`, tenantID, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []PanelObservation{}
	for rows.Next() {
		item, scanErr := scanPanelObservation(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		if _, getErr := s.GetRun(ctx, tenantID, runID); getErr != nil {
			return nil, getErr
		}
	}
	return items, nil
}

const observationPageSize = 100

// 同一只读快照覆盖所有批次。草稿在读取期间追加时，游标不能混入新行；完成写入仍会另行复核样本数量。
func (s *PostgresStore) VisitObservations(ctx context.Context, tenantID, runID string, visit func(Observation)) error {
	if s.db == nil {
		return ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var cursor pagination.Cursor
	for {
		count, err := visitObservationPage(ctx, tx, tenantID, runID, &cursor, visit)
		if err != nil {
			return err
		}
		if count < observationPageSize {
			break
		}
	}
	if cursor.ID == "" {
		// 空运行与其它租户的运行使用同一观测查询，只有本租户存在的运行才可返回空结果。
		var exists bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM grading_evaluation_run WHERE tenant_id=$1::uuid AND id=$2::uuid)`, tenantID, runID).Scan(&exists)
		if err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
	}
	return tx.Commit()
}

func visitObservationPage(ctx context.Context, tx *sql.Tx, tenantID, runID string, cursor *pagination.Cursor, visit func(Observation)) (int, error) {
	query := `
SELECT id::text,run_id::text,response_key,response_fingerprint,reference_kind,subject,archetype,ocr_quality,answer_length,rubric_complexity,
       reference_score,model_score,max_score,reference_score_band,page_match_correct,crop_iou,transcription_cer,formula_exact,
       rubric_criterion_agreement,error_source,needs_human_review,reference_reviewer_count,reference_adjudicated,observed_at
FROM grading_evaluation_observation WHERE tenant_id=$1::uuid AND run_id=$2::uuid`
	args := []any{tenantID, runID, observationPageSize}
	if cursor.ID != "" {
		query += ` AND (observed_at,id)>($4::timestamptz,$5::uuid)`
		args = append(args, cursor.CreatedAt, cursor.ID)
	}
	rows, err := tx.QueryContext(ctx, query+` ORDER BY observed_at,id LIMIT $3`, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		item, scanErr := scanObservation(rows)
		if scanErr != nil {
			return 0, scanErr
		}
		visit(item)
		*cursor = pagination.Cursor{CreatedAt: item.ObservedAt, ID: item.ID}
		count++
	}
	return count, rows.Err()
}

// 完成事务先锁父运行并核对观测数，再写入派生指标；已提交的新样本使计数检查失败，等锁的追加在完成后被拒绝。
func (s *PostgresStore) ReplaceComputed(ctx context.Context, tenantID, runID string, expectedCount int, slices []SliceMetric, difficulty []ResponseDifficulty, at time.Time) (Run, error) {
	if s.db == nil {
		return Run{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, err
	}
	defer tx.Rollback()
	var status string
	if err = tx.QueryRowContext(ctx, `SELECT status FROM grading_evaluation_run WHERE tenant_id=$1::uuid AND id=$2::uuid FOR UPDATE`, tenantID, runID).Scan(&status); err != nil {
		return Run{}, mapStoreError(err)
	}
	if status != string(RunDraft) {
		return Run{}, ErrStateConflict
	}
	var actual int
	if err = tx.QueryRowContext(ctx, `SELECT
  (SELECT count(*) FROM grading_evaluation_observation WHERE tenant_id=$1::uuid AND run_id=$2::uuid)
  + (SELECT count(*) FROM grading_panel_evaluation_observation WHERE tenant_id=$1::uuid AND run_id=$2::uuid)`, tenantID, runID).Scan(&actual); err != nil {
		return Run{}, err
	}
	if actual != expectedCount {
		return Run{}, ErrConflict
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM grading_evaluation_slice_metric WHERE tenant_id=$1::uuid AND run_id=$2::uuid`, tenantID, runID); err != nil {
		return Run{}, mapStoreError(err)
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM grading_evaluation_response_difficulty WHERE tenant_id=$1::uuid AND run_id=$2::uuid`, tenantID, runID); err != nil {
		return Run{}, mapStoreError(err)
	}
	at = at.UTC()
	if err := insertEvaluationSliceMetrics(ctx, tx, tenantID, runID, slices, at); err != nil {
		return Run{}, mapStoreError(err)
	}
	if err := insertEvaluationDifficulty(ctx, tx, tenantID, runID, difficulty, at); err != nil {
		return Run{}, mapStoreError(err)
	}
	row := tx.QueryRowContext(ctx, `
UPDATE grading_evaluation_run SET status='completed',completed_at=$3 WHERE tenant_id=$1::uuid AND id=$2::uuid AND status='draft'
RETURNING id::text,tenant_id::text,run_key,display_name,model_reference,prompt_version,rubric_version,dataset_reference,dataset_sha256,
          status,created_by::text,created_at,completed_at,invalidated_at,invalidation_reason`, tenantID, runID, at)
	run, err := scanRun(row)
	if err != nil {
		return Run{}, mapStoreError(err)
	}
	run.ObservationCount = actual
	if err = tx.Commit(); err != nil {
		return Run{}, mapStoreError(err)
	}
	return run, nil
}

func insertEvaluationSliceMetrics(ctx context.Context, tx *sql.Tx, tenantID, runID string, items []SliceMetric, at time.Time) error {
	size := len(items)
	if size == 0 {
		return nil
	}
	dimensions, values, qwkReasons := make([]string, size), make([]string, size), make([]string, size)
	counts := make([]int, size)
	mae, exact, withinOne := make([]float64, size), make([]float64, size), make([]float64, size)
	severe, falseZero, falseFull := make([]float64, size), make([]float64, size), make([]float64, size)
	qwk := make([]*float64, size)
	for i, item := range items {
		metrics := item.Metrics
		dimensions[i], values[i], counts[i] = item.Dimension, item.Value, metrics.SampleCount
		mae[i], exact[i], withinOne[i] = metrics.MAE, metrics.ExactRate, metrics.WithinOneRate
		severe[i], falseZero[i], falseFull[i] = metrics.SevereErrorRate, metrics.FalseZeroRate, metrics.FalseFullRate
		qwk[i], qwkReasons[i] = metrics.QWK, metrics.QWKUnavailableReason
	}
	// 每列沿用同一输入行序，QWK 缺失仍写 SQL NULL。批次共用父运行的租户、运行 ID 和本次计算时间。
	_, err := tx.ExecContext(ctx, `
INSERT INTO grading_evaluation_slice_metric(
 tenant_id,run_id,dimension,slice_value,sample_count,mae,exact_rate,within_one_rate,severe_error_rate,false_zero_rate,false_full_rate,qwk,qwk_unavailable_reason,computed_at
)
SELECT $1::uuid,$2::uuid,d.dimension,d.slice_value,d.sample_count,d.mae,d.exact_rate,d.within_one_rate,
       d.severe_error_rate,d.false_zero_rate,d.false_full_rate,d.qwk,d.qwk_unavailable_reason,$3
FROM unnest($4::text[],$5::text[],$6::int[],$7::float8[],$8::float8[],$9::float8[],$10::float8[],
            $11::float8[],$12::float8[],$13::float8[],$14::text[]) AS d(
 dimension,slice_value,sample_count,mae,exact_rate,within_one_rate,severe_error_rate,false_zero_rate,false_full_rate,qwk,qwk_unavailable_reason
)`, tenantID, runID, at, dimensions, values, counts, mae, exact, withinOne, severe, falseZero, falseFull, qwk, qwkReasons)
	return err
}

func insertEvaluationDifficulty(ctx context.Context, tx *sql.Tx, tenantID, runID string, items []ResponseDifficulty, at time.Time) error {
	size := len(items)
	if size == 0 {
		return nil
	}
	keys, fingerprints, bands := make([]string, size), make([]string, size), make([]string, size)
	scores, normalizedErrors := make([]float64, size), make([]float64, size)
	severe := make([]bool, size)
	ocrQualities, lengths := make([]string, size), make([]string, size)
	complexities, notes := make([]string, size), make([]string, size)
	for i, item := range items {
		keys[i], fingerprints[i], bands[i] = item.ResponseKey, item.ResponseFingerprint, item.DifficultyBand
		scores[i], normalizedErrors[i], severe[i] = item.DifficultyScore, item.NormalizedError, item.SevereError
		ocrQualities[i], lengths[i], complexities[i], notes[i] = item.OCRQuality, item.AnswerLength, item.RubricComplexity, item.EvidenceNote
	}
	// 原有约束仍逐条校验。任一结果被拒绝时，前面的分段写入也会随事务回滚。
	_, err := tx.ExecContext(ctx, `
INSERT INTO grading_evaluation_response_difficulty(
 tenant_id,run_id,response_key,response_fingerprint,difficulty_score,difficulty_band,normalized_error,severe_error,ocr_quality,answer_length,rubric_complexity,evidence_note,computed_at
)
SELECT $1::uuid,$2::uuid,d.response_key,d.response_fingerprint,d.difficulty_score,d.difficulty_band,d.normalized_error,
       d.severe_error,d.ocr_quality,d.answer_length,d.rubric_complexity,d.evidence_note,$3
FROM unnest($4::text[],$5::text[],$6::float8[],$7::text[],$8::float8[],$9::bool[],
            $10::text[],$11::text[],$12::text[],$13::text[]) AS d(
 response_key,response_fingerprint,difficulty_score,difficulty_band,normalized_error,severe_error,ocr_quality,answer_length,rubric_complexity,evidence_note
)`, tenantID, runID, at, keys, fingerprints, scores, bands, normalizedErrors, severe, ocrQualities, lengths, complexities, notes)
	return err
}

func (s *PostgresStore) ListSliceMetrics(ctx context.Context, tenantID, runID string) ([]SliceMetric, error) {
	if s.db == nil {
		return nil, ErrInvalidInput
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id::text,run_id::text,dimension,slice_value,sample_count,mae,exact_rate,within_one_rate,severe_error_rate,false_zero_rate,false_full_rate,qwk,qwk_unavailable_reason,computed_at
FROM grading_evaluation_slice_metric WHERE tenant_id=$1::uuid AND run_id=$2::uuid ORDER BY dimension,slice_value`, tenantID, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []SliceMetric{}
	for rows.Next() {
		item, scanErr := scanSliceMetric(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		if _, getErr := s.GetRun(ctx, tenantID, runID); getErr != nil {
			return nil, getErr
		}
	}
	return items, nil
}

func (s *PostgresStore) ListResponseDifficulty(ctx context.Context, tenantID, runID string) ([]ResponseDifficulty, error) {
	if s.db == nil {
		return nil, ErrInvalidInput
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id::text,run_id::text,response_key,response_fingerprint,difficulty_score,difficulty_band,normalized_error,severe_error,ocr_quality,answer_length,rubric_complexity,evidence_note,computed_at
FROM grading_evaluation_response_difficulty WHERE tenant_id=$1::uuid AND run_id=$2::uuid ORDER BY difficulty_score DESC,response_key`, tenantID, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ResponseDifficulty{}
	for rows.Next() {
		item, scanErr := scanDifficulty(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		if _, getErr := s.GetRun(ctx, tenantID, runID); getErr != nil {
			return nil, getErr
		}
	}
	return items, nil
}

func (s *PostgresStore) InvalidateRun(ctx context.Context, tenantID, runID, reason string, at time.Time) (Run, error) {
	if s.db == nil {
		return Run{}, ErrInvalidInput
	}
	row := s.db.QueryRowContext(ctx, `
UPDATE grading_evaluation_run SET status='invalidated',invalidated_at=$3,invalidation_reason=$4
WHERE tenant_id=$1::uuid AND id=$2::uuid AND status <> 'invalidated'
RETURNING id::text,tenant_id::text,run_key,display_name,model_reference,prompt_version,rubric_version,dataset_reference,dataset_sha256,
          status,created_by::text,created_at,completed_at,invalidated_at,invalidation_reason`, tenantID, runID, at.UTC(), reason)
	run, err := scanRun(row)
	if err != nil {
		return Run{}, mapStoreError(err)
	}
	var count int
	if err = s.db.QueryRowContext(ctx, `SELECT
  (SELECT count(*) FROM grading_evaluation_observation WHERE tenant_id=$1::uuid AND run_id=$2::uuid)
  + (SELECT count(*) FROM grading_panel_evaluation_observation WHERE tenant_id=$1::uuid AND run_id=$2::uuid)`, tenantID, runID).Scan(&count); err != nil {
		return Run{}, err
	}
	run.ObservationCount = count
	return run, nil
}

type scanner interface{ Scan(...any) error }

func scanRun(row scanner) (Run, error) {
	var item Run
	var createdBy sql.NullString
	var completedAt, invalidatedAt sql.NullTime
	err := row.Scan(&item.ID, &item.TenantID, &item.Key, &item.DisplayName, &item.ModelReference, &item.PromptVersion, &item.RubricVersion, &item.DatasetReference, &item.DatasetSHA256, &item.Status, &createdBy, &item.CreatedAt, &completedAt, &invalidatedAt, &item.InvalidationReason)
	if err != nil {
		return Run{}, err
	}
	item.CreatedBy = createdBy.String
	if completedAt.Valid {
		item.CompletedAt = &completedAt.Time
	}
	if invalidatedAt.Valid {
		item.InvalidatedAt = &invalidatedAt.Time
	}
	return item, nil
}
func scanRunWithCount(row scanner) (Run, error) {
	var item Run
	var createdBy sql.NullString
	var completedAt, invalidatedAt sql.NullTime
	err := row.Scan(
		&item.ID, &item.TenantID, &item.Key, &item.DisplayName, &item.ModelReference, &item.PromptVersion, &item.RubricVersion,
		&item.DatasetReference, &item.DatasetSHA256, &item.Status, &createdBy, &item.CreatedAt, &completedAt, &invalidatedAt,
		&item.InvalidationReason, &item.ObservationCount,
	)
	if err != nil {
		return Run{}, err
	}
	item.CreatedBy = createdBy.String
	if completedAt.Valid {
		item.CompletedAt = &completedAt.Time
	}
	if invalidatedAt.Valid {
		item.InvalidatedAt = &invalidatedAt.Time
	}
	return item, nil
}

func scanObservation(row scanner) (Observation, error) {
	var item Observation
	err := row.Scan(
		&item.ID, &item.RunID, &item.ResponseKey, &item.ResponseFingerprint, &item.ReferenceKind, &item.Subject, &item.Archetype,
		&item.OCRQuality, &item.AnswerLength, &item.RubricComplexity, &item.ReferenceScore, &item.ModelScore, &item.MaxScore,
		&item.ReferenceScoreBand, &item.PageMatchCorrect, &item.CropIoU, &item.TranscriptionCER, &item.FormulaExact,
		&item.RubricAgreement, &item.ErrorSource, &item.NeedsHumanReview, &item.ReferenceReviewers, &item.ReferenceAdjudicated,
		&item.ObservedAt,
	)
	return item, err
}

func scanPanelObservation(row scanner) (PanelObservation, error) {
	var item PanelObservation
	var scoreC, resolved sql.NullFloat64
	err := row.Scan(
		&item.ID, &item.RunID, &item.ResponseKey, &item.ResponseFingerprint, &item.EducationStage, &item.Subject, &item.Archetype,
		&item.ReferenceKind, &item.ReferenceScore, &item.MaxScore, &item.ScoreA, &item.ScoreB, &scoreC, &resolved,
		&item.ArbitrationTriggered, &item.ResolutionSource, &item.HumanEscalated, &item.ReferenceReviewers,
		&item.ReferenceAdjudicated, &item.PrimaryACostMicros, &item.PrimaryBCostMicros, &item.ArbiterCostMicros,
		&item.ObservedAt,
	)
	if err != nil {
		return PanelObservation{}, err
	}
	if scoreC.Valid {
		value := scoreC.Float64
		item.ScoreC = &value
	}
	if resolved.Valid {
		value := resolved.Float64
		item.ResolvedScore = &value
	}
	item.ObservedAt = item.ObservedAt.UTC()
	return item, nil
}

func scanSliceMetric(row scanner) (SliceMetric, error) {
	var item SliceMetric
	var qwk sql.NullFloat64
	err := row.Scan(
		&item.ID, &item.RunID, &item.Dimension, &item.Value, &item.Metrics.SampleCount, &item.Metrics.MAE,
		&item.Metrics.ExactRate, &item.Metrics.WithinOneRate, &item.Metrics.SevereErrorRate, &item.Metrics.FalseZeroRate,
		&item.Metrics.FalseFullRate, &qwk, &item.Metrics.QWKUnavailableReason, &item.ComputedAt,
	)
	if err != nil {
		return SliceMetric{}, err
	}
	if qwk.Valid {
		value := qwk.Float64
		item.Metrics.QWK, item.Metrics.QWKAvailable = &value, true
	}
	return item, nil
}

func scanDifficulty(row scanner) (ResponseDifficulty, error) {
	var item ResponseDifficulty
	err := row.Scan(
		&item.ID, &item.RunID, &item.ResponseKey, &item.ResponseFingerprint, &item.DifficultyScore, &item.DifficultyBand,
		&item.NormalizedError, &item.SevereError, &item.OCRQuality, &item.AnswerLength, &item.RubricComplexity,
		&item.EvidenceNote, &item.ComputedAt,
	)
	return item, err
}

func mapStoreError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrConflict
		case "23514", "23503", "22P02":
			return ErrInvalidInput
		}
	}
	return err
}

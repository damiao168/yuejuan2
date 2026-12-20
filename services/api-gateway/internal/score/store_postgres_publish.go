package score

import (
	"context"
	"database/sql"

	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
	"edugrade-enterprise/services/api-gateway/internal/db"
)

func (s *PostgresStore) ConfirmGrades(ctx context.Context, tenantID string, examID string, actorID string, input ConfirmInput) ([]SubmissionGrade, error) {
	if !db.IsCanonicalUUID(examID) {
		return nil, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var replay []SubmissionGrade
	identity := commandreceipt.Identity{TenantID: tenantID, ActorID: actorID, Operation: "score.confirm", TargetID: examID}
	if found, err := commandreceipt.Load(ctx, tx, identity, input, &replay); err != nil || found {
		return replay, err
	}
	if err := lockExamTx(ctx, tx, tenantID, examID); err != nil {
		return nil, err
	}
	quality, err := s.qualityReportTx(ctx, tx, tenantID, examID, false)
	if err != nil {
		return nil, err
	}
	if !quality.Passed {
		return nil, ErrQualityGateFailed
	}
	count, err := s.countSubmissionGradesTx(ctx, tx, tenantID, examID)
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, ErrNotFound
	}
	if invalid, err := s.countUnexpectedSubmissionStatusesTx(ctx, tx, tenantID, examID, "pending_confirmation"); err != nil {
		return nil, err
	} else if invalid > 0 {
		return nil, ErrInvalidTransition
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE submission_grade
SET status = 'confirmed', confirmed_by = $3::uuid, confirmed_at = now(), revision = revision + 1, updated_at = now()
WHERE tenant_id = $1 AND exam_id = $2::uuid AND deleted_at IS NULL AND locked = false AND status = 'pending_confirmation'
`, tenantID, examID, actorID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE final_grade
SET status = 'confirmed', updated_at = now()
WHERE tenant_id = $1 AND exam_id = $2::uuid AND deleted_at IS NULL AND locked = false AND status = 'pending_confirmation'
`, tenantID, examID); err != nil {
		return nil, err
	}
	grades, err := s.listGradesTx(ctx, tx, tenantID, examID, true)
	if err != nil {
		return nil, err
	}
	if err := commandreceipt.Save(ctx, tx, identity, input, grades); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return grades, nil
}

// PublishGrades 保留旧调用签名，正式发布和回执均交给不可变版本发布器。
func (s *PostgresStore) PublishGrades(ctx context.Context, tenantID, examID, actorID string, input PublishInput) (PublishResult, error) {
	return s.publications.publish(ctx, tenantID, examID, actorID, input)
}

func (s *PostgresStore) hasLockedGradesTx(ctx context.Context, tx *sql.Tx, tenantID string, examID string) (bool, error) {
	count, err := scalarCountTx(ctx, tx, `SELECT COUNT(*) FROM submission_grade
WHERE tenant_id = $1 AND exam_id = $2::uuid AND deleted_at IS NULL AND (locked = true OR status IN ('published', 'locked'))`, tenantID, examID)
	return count > 0, err
}

func (s *PostgresStore) countSubmissionGradesTx(ctx context.Context, tx *sql.Tx, tenantID string, examID string) (int, error) {
	// 发布前预览还会传入非规范 ID。总分计数沿用原文本等值的零匹配，不能沿用名册的宽松匹配。
	return scalarCountTx(ctx, tx, `SELECT COUNT(*) FROM submission_grade WHERE tenant_id = $1 AND exam_id = $2::uuid AND deleted_at IS NULL`, tenantID, gradeReadUUID(examID))
}

func (s *PostgresStore) countUnexpectedSubmissionStatusesTx(ctx context.Context, tx *sql.Tx, tenantID string, examID string, allowedStatus string) (int, error) {
	return scalarCountTx(ctx, tx, `SELECT COUNT(*) FROM submission_grade
WHERE tenant_id = $1 AND exam_id = $2::uuid AND deleted_at IS NULL
  AND (locked = true OR status <> $3)`, tenantID, examID, allowedStatus)
}

// 汇总、确认和发布准备共用考试锁。锁按文本取哈希，写入入口须先拒绝同一 UUID 的其他写法。
func lockExamTx(ctx context.Context, tx *sql.Tx, tenantID string, examID string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1), hashtext($2))`, tenantID, examID)
	return err
}

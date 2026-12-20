package paper

import (
	"context"
	"database/sql"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

// 任务创建、领取和结果提交先取得与整场归档相同的考试锁，再锁任务行。
// 业务 status 不包含管理归档，必须同时读取学科及父场次；等待锁之后用新语句读取当前事实。
func lockRubricDraftExamTx(ctx context.Context, tx *sql.Tx, tenantID, examID string) (string, bool, error) {
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1),hashtext($2))`, tenantID, examID); err != nil {
		return "", false, err
	}
	return readRubricDraftExamState(ctx, tx, tenantID, examID)
}

func tryLockRubricDraftExam(ctx context.Context, tx *sql.Tx, tenantID, examID string) (bool, error) {
	var locked bool
	err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtext($1),hashtext($2))`, tenantID, examID).Scan(&locked)
	if err != nil || !locked {
		return false, err
	}
	_, archived, err := readRubricDraftExamState(ctx, tx, tenantID, examID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return !archived, err
}

func readRubricDraftExamState(ctx context.Context, tx *sql.Tx, tenantID, examID string) (string, bool, error) {
	var status string
	var archived bool
	err := tx.QueryRowContext(ctx, `SELECT e.status,e.archived_at IS NOT NULL OR e.status='archived'
  OR COALESCE(parent.archived_at IS NOT NULL OR parent.status='archived',false)
FROM exam e LEFT JOIN exam_session parent ON parent.tenant_id=e.tenant_id AND parent.id=e.exam_session_id
WHERE e.tenant_id=$1::uuid AND e.id=$2::uuid AND e.deleted_at IS NULL`, tenantID, examID).Scan(&status, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrNotFound
	}
	return status, archived, err
}

func (s *PostgresStore) cleanupExpiredRubricDraftJobs(ctx context.Context) error {
	// 五个槽最多有五条需要恢复的记录，每场考试单独提交，繁忙时留给下一轮。
	rows, err := s.db.QueryContext(ctx, `SELECT j.tenant_id::text,j.exam_id::text,j.id::text,t.id::text,j.created_at
FROM question_rubric_draft_job j`+rubricDraftRuntimeJoin+`
WHERE j.execution_slot IS NOT NULL AND j.status IN ('running','cancelling') AND j.lease_until<=statement_timestamp()
ORDER BY j.lease_until,j.id`)
	if err != nil {
		return err
	}
	candidates, err := scanRubricDraftCandidates(rows)
	if err != nil {
		return err
	}
	for _, candidate := range candidates {
		if err := s.expireRubricDraftCandidate(ctx, candidate); err != nil {
			return err
		}
	}
	return nil
}

func (s *PostgresStore) expireRubricDraftCandidate(ctx context.Context, candidate rubricDraftCandidate) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	mutable, err := tryLockRubricDraftExam(ctx, tx, candidate.tenantID, candidate.examID)
	if err != nil || !mutable {
		return err
	}
	var status, token string
	err = tx.QueryRowContext(ctx, `
SELECT status,lease_token FROM question_rubric_draft_job WHERE tenant_id=$1 AND id=$2
AND status IN ('running','cancelling') AND lease_until<=clock_timestamp() FOR UPDATE SKIP LOCKED`, candidate.tenantID, candidate.jobID).Scan(&status, &token)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	done := workerruntime.StatusFailed
	if status == "cancelling" {
		done = workerruntime.StatusCancelled
	}
	// 已过期的调用可能付过费。结算失败或取消，并关闭统一队列尝试，不能把原任务重新排队。
	if _, err := workerruntime.ExpireRubricDraftTaskInTx(ctx, tx, candidate.tenantID, candidate.taskID, token, done); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE question_rubric_draft_job SET status=$3,
payload=jsonb_set(payload,'{Job,error}',to_jsonb('执行中断，请手动重试；上次调用可能已计费'::text)),
lease_token='',lease_until=NULL,execution_slot=NULL,updated_at=clock_timestamp()
WHERE tenant_id=$1 AND id=$2`, candidate.tenantID, candidate.jobID, done)
	if err != nil {
		return err
	}
	return tx.Commit()
}

package grading

import (
	"context"
	"database/sql"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

// BeginScoringRunCancellation 先持久化 cancelling，再交由请求或后台协调器接续停用任务。
func (s *PostgresStore) BeginScoringRunCancellation(ctx context.Context, tenantID, runID string) (ScoringRun, []string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ScoringRun{}, nil, err
	}
	defer tx.Rollback()
	run, err := scanScoringRun(tx.QueryRowContext(ctx, scoringRunSelect+` WHERE tenant_id=$1::uuid AND id=$2::uuid AND deleted_at IS NULL FOR UPDATE`, tenantID, runID))
	if err != nil {
		return ScoringRun{}, nil, err
	}
	if run.Status == "cancelled" {
		return run, []string{}, tx.Commit()
	}
	if run.Status != "cancelling" {
		if run.Status != "queued" && run.Status != "processing" && run.Status != "needs_review" && run.Status != "failed" {
			return ScoringRun{}, nil, ErrInvalidTransition
		}
		if _, err = tx.ExecContext(ctx, `UPDATE scoring_run SET status='cancelling',updated_at=now() WHERE tenant_id=$1::uuid AND id=$2::uuid`, tenantID, runID); err != nil {
			return ScoringRun{}, nil, err
		}
	}
	rows, err := tx.QueryContext(ctx, `
SELECT o.runtime_task_id::text
FROM omr_run o
JOIN agent_worker_task wt ON wt.tenant_id=o.tenant_id AND wt.id=o.runtime_task_id
WHERE o.tenant_id=$1::uuid AND o.scoring_run_id=$2::uuid AND o.runtime_task_id IS NOT NULL AND o.deleted_at IS NULL
  AND wt.status IN ('queued','leased','running')
UNION
SELECT wt.id::text
FROM subjective_grading_batch batch
JOIN subjective_grading_run ai_run ON ai_run.tenant_id=batch.tenant_id AND ai_run.batch_id=batch.id AND ai_run.deleted_at IS NULL
JOIN agent_worker_task wt ON wt.tenant_id=ai_run.tenant_id AND wt.source_type='subjective_grading_run' AND wt.source_id=ai_run.id
WHERE batch.tenant_id=$1::uuid AND batch.scoring_run_id=$2::uuid AND batch.deleted_at IS NULL
  AND wt.status IN ('queued','leased','running')
UNION
SELECT wt.id::text FROM scoring_run_item item JOIN agent_worker_task wt ON wt.tenant_id=item.tenant_id AND wt.id=item.runtime_task_id
WHERE item.tenant_id=$1::uuid AND item.scoring_run_id=$2::uuid AND wt.status IN ('queued','leased','running')`, tenantID, runID)
	if err != nil {
		return ScoringRun{}, nil, err
	}
	defer rows.Close()
	taskIDs := []string{}
	for rows.Next() {
		var taskID string
		if err := rows.Scan(&taskID); err != nil {
			rows.Close()
			return ScoringRun{}, nil, err
		}
		taskIDs = append(taskIDs, taskID)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return ScoringRun{}, nil, err
	}
	if err = rows.Close(); err != nil {
		return ScoringRun{}, nil, err
	}
	run, err = scanScoringRun(tx.QueryRowContext(ctx, scoringRunSelect+` WHERE tenant_id=$1::uuid AND id=$2::uuid`, tenantID, runID))
	if err != nil {
		return ScoringRun{}, nil, err
	}
	return run, taskIDs, tx.Commit()
}

// FinalizeScoringRunCancellation 仅在后台任务均已停止后作废未完成阅卷和本轮成绩，已锁定的 final_grade 不删除。
func (s *PostgresStore) FinalizeScoringRunCancellation(ctx context.Context, tenantID, runID string) (ScoringRun, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ScoringRun{}, err
	}
	defer tx.Rollback()
	run, err := scanScoringRun(tx.QueryRowContext(ctx, scoringRunSelect+` WHERE tenant_id=$1::uuid AND id=$2::uuid AND deleted_at IS NULL FOR UPDATE`, tenantID, runID))
	if err != nil {
		return ScoringRun{}, err
	}
	if run.Status == "cancelled" {
		return run, tx.Commit()
	}
	if run.Status != "cancelling" {
		return ScoringRun{}, ErrInvalidTransition
	}
	var active int
	if err = tx.QueryRowContext(ctx, `
SELECT count(*)
FROM omr_run o
JOIN agent_worker_task wt ON wt.tenant_id=o.tenant_id AND wt.id=o.runtime_task_id
WHERE o.tenant_id=$1::uuid AND o.scoring_run_id=$2::uuid AND o.deleted_at IS NULL
  AND wt.status IN ('queued','leased','running')`, tenantID, runID).Scan(&active); err != nil {
		return ScoringRun{}, err
	}
	if active > 0 {
		return ScoringRun{}, ErrInvalidTransition
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM scoring_run_item item JOIN agent_worker_task wt ON wt.tenant_id=item.tenant_id AND wt.id=item.runtime_task_id WHERE item.tenant_id=$1::uuid AND item.scoring_run_id=$2::uuid AND wt.status IN ('queued','leased','running')`, tenantID, runID).Scan(&active); err != nil {
		return ScoringRun{}, err
	}
	if active > 0 {
		return ScoringRun{}, ErrInvalidTransition
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM subjective_grading_batch batch
JOIN subjective_grading_run ai_run ON ai_run.tenant_id=batch.tenant_id AND ai_run.batch_id=batch.id AND ai_run.deleted_at IS NULL
JOIN agent_worker_task wt ON wt.tenant_id=ai_run.tenant_id AND wt.source_type='subjective_grading_run' AND wt.source_id=ai_run.id
WHERE batch.tenant_id=$1::uuid AND batch.scoring_run_id=$2::uuid AND batch.deleted_at IS NULL
  AND wt.status IN ('queued','leased','running')`, tenantID, runID).Scan(&active); err != nil {
		return ScoringRun{}, err
	}
	if active > 0 {
		return ScoringRun{}, ErrInvalidTransition
	}
	if _, err = tx.ExecContext(ctx, `UPDATE subjective_grading_batch SET status='cancelled',updated_at=now()
WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND deleted_at IS NULL AND status <> 'cancelled'`, tenantID, runID); err != nil {
		return ScoringRun{}, err
	}
	// 任务停止后关闭仍活跃的来源，已接受的建议和失败原因继续保留供审计。
	if _, err = tx.ExecContext(ctx, `
UPDATE subjective_grading_run ai
SET status='failed',error_code='scoring_run_cancelled',completed_at=now(),updated_at=now()
WHERE ai.tenant_id=$1::uuid AND ai.deleted_at IS NULL AND ai.status IN ('queued','processing')
  AND (
    EXISTS(SELECT 1 FROM subjective_grading_batch b
           WHERE b.tenant_id=ai.tenant_id AND b.id=ai.batch_id AND b.scoring_run_id=$2::uuid AND b.deleted_at IS NULL)
    OR EXISTS(SELECT 1 FROM scoring_run_item item
              WHERE item.tenant_id=ai.tenant_id AND item.scoring_run_id=$2::uuid AND item.subjective_run_id=ai.id)
  )`, tenantID, runID); err != nil {
		return ScoringRun{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE omr_run SET status='invalidated',completed_at=COALESCE(completed_at,now()),updated_at=now() WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND status IN ('queued','processing','retryable_error','terminal_error') AND deleted_at IS NULL`, tenantID, runID); err != nil {
		return ScoringRun{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE review_task SET status='cancelled',assigned_to=NULL,claimed_at=NULL,claim_expires_at=NULL,return_reason='scoring_run_cancelled',revision=revision+1,updated_at=now() WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND status IN ('pending','assigned','in_progress','returned') AND deleted_at IS NULL`, tenantID, runID); err != nil {
		return ScoringRun{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE arbitration_task arb SET status='cancelled',assigned_to=NULL,revision=arb.revision+1,updated_at=now()
FROM double_mark_session dm JOIN review_task rt ON rt.tenant_id=dm.tenant_id AND rt.id=dm.first_review_task_id
WHERE arb.tenant_id=$1::uuid AND arb.double_mark_session_id=dm.id AND rt.scoring_run_id=$2::uuid
AND arb.status IN ('pending','assigned') AND arb.deleted_at IS NULL`, tenantID, runID); err != nil {
		return ScoringRun{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE double_mark_session dm SET status='cancelled',updated_at=now()
FROM review_task rt WHERE dm.tenant_id=$1::uuid AND rt.tenant_id=dm.tenant_id AND rt.id=dm.first_review_task_id
AND rt.scoring_run_id=$2::uuid AND dm.status IN ('pending','first_submitted','second_submitted','needs_arbitration') AND dm.deleted_at IS NULL`, tenantID, runID); err != nil {
		return ScoringRun{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE question_grade SET is_current=false,status='invalidated'
WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND is_current AND deleted_at IS NULL`, tenantID, runID); err != nil {
		return ScoringRun{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE scoring_run_item SET processing_status='cancelled',next_action='none',retryable=false,revision=revision+1,updated_at=now() WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND processing_status NOT IN ('succeeded','superseded','cancelled')`, tenantID, runID); err != nil {
		return ScoringRun{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE final_grade fg SET deleted_at=now(),updated_at=now()
FROM double_mark_session dm JOIN review_task rt ON rt.tenant_id=dm.tenant_id AND rt.id=dm.first_review_task_id
WHERE fg.tenant_id=$1::uuid AND fg.double_mark_session_id=dm.id AND rt.scoring_run_id=$2::uuid AND fg.deleted_at IS NULL AND NOT fg.locked`, tenantID, runID); err != nil {
		return ScoringRun{}, err
	}
	run, err = scanScoringRun(tx.QueryRowContext(ctx, `
UPDATE scoring_run
SET status='cancelled',cancelled_at=now(),completed_at=now(),queued_count=0,review_count=0,updated_at=now()
WHERE tenant_id=$1::uuid AND id=$2::uuid
RETURNING `+scoringRunColumns, tenantID, runID))
	if err != nil {
		return ScoringRun{}, err
	}
	return run, tx.Commit()
}

func (s *PostgresStore) ListFailedOMRTasks(ctx context.Context, tenantID, runID string) ([]FailedOMRTask, error) {
	if _, err := scanScoringRun(s.db.QueryRowContext(ctx, scoringRunSelect+` WHERE tenant_id=$1::uuid AND id=$2::uuid AND deleted_at IS NULL`, tenantID, runID)); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT o.id::text,o.runtime_task_id::text
FROM omr_run o
JOIN agent_worker_task wt ON wt.tenant_id=o.tenant_id AND wt.id=o.runtime_task_id
JOIN scoring_run sr ON sr.tenant_id=o.tenant_id AND sr.id=o.scoring_run_id
WHERE o.tenant_id=$1::uuid AND o.scoring_run_id=$2::uuid AND o.status='terminal_error' AND o.deleted_at IS NULL
  AND sr.status NOT IN ('cancelling','cancelled') AND wt.status IN ('failed','dead_letter')
ORDER BY o.created_at`, tenantID, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []FailedOMRTask{}
	for rows.Next() {
		var item FailedOMRTask
		if err := rows.Scan(&item.OMRRunID, &item.RuntimeTaskID); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *PostgresStore) PrepareOMRRetry(ctx context.Context, tenantID, omrRunID string) (FailedOMRTask, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FailedOMRTask{}, err
	}
	defer tx.Rollback()
	item, err := s.prepareOMRRetryTx(ctx, tx, tenantID, omrRunID)
	if err != nil {
		return FailedOMRTask{}, err
	}
	return item, tx.Commit()
}

func (s *PostgresStore) prepareOMRRetryTx(ctx context.Context, tx *sql.Tx, tenantID, omrRunID string) (FailedOMRTask, error) {
	var item FailedOMRTask
	var runStatus string
	err := tx.QueryRowContext(ctx, `
SELECT o.id::text,o.runtime_task_id::text,sr.status
FROM omr_run o
JOIN scoring_run sr ON sr.tenant_id=o.tenant_id AND sr.id=o.scoring_run_id
WHERE o.tenant_id=$1::uuid AND o.id=$2::uuid AND o.deleted_at IS NULL
FOR UPDATE OF o,sr`, tenantID, omrRunID).Scan(&item.OMRRunID, &item.RuntimeTaskID, &runStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return FailedOMRTask{}, ErrNotFound
	}
	if err != nil {
		return FailedOMRTask{}, err
	}
	if runStatus == "cancelling" || runStatus == "cancelled" {
		return FailedOMRTask{}, ErrInvalidTransition
	}
	result, err := tx.ExecContext(ctx, `UPDATE omr_run SET status='queued',completed_at=NULL,updated_at=now() WHERE tenant_id=$1::uuid AND id=$2::uuid AND status='terminal_error'`, tenantID, omrRunID)
	if err != nil {
		return FailedOMRTask{}, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return FailedOMRTask{}, ErrInvalidTransition
	}
	return item, nil
}

// RetryOMRTask 不依赖补偿写入：来源准备、runtime 重新入队及父汇总要么全部成功，要么保留原终止失败。
func (s *PostgresStore) RetryOMRTask(ctx context.Context, tenantID, omrRunID string) (FailedOMRTask, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FailedOMRTask{}, err
	}
	defer tx.Rollback()
	item, err := s.prepareOMRRetryTx(ctx, tx, tenantID, omrRunID)
	if err != nil {
		return FailedOMRTask{}, err
	}
	task, err := workerruntime.RequeueTaskInTx(ctx, tx, tenantID, item.RuntimeTaskID)
	if err != nil {
		return FailedOMRTask{}, err
	}
	if task.SourceType != "omr_run" || task.SourceID != omrRunID {
		return FailedOMRTask{}, ErrInvalidTransition
	}
	var runID string
	if err = tx.QueryRowContext(ctx, `SELECT scoring_run_id::text FROM omr_run WHERE tenant_id=$1::uuid AND id=$2::uuid`, tenantID, omrRunID).Scan(&runID); err != nil {
		return FailedOMRTask{}, err
	}
	if _, err = s.refreshScoringRunTx(ctx, tx, tenantID, runID); err != nil {
		return FailedOMRTask{}, err
	}
	return item, tx.Commit()
}

// RestoreOMRRetry 用于外部 Worker 重试未成功时恢复业务状态；只撤回仍处于 queued 的准备结果。
// 生产评分重试使用 RetryOMRTask 的单事务命令，不依赖这项兼容补偿。
func (s *PostgresStore) RestoreOMRRetry(ctx context.Context, tenantID, omrRunID string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE omr_run SET status='terminal_error',completed_at=now(),updated_at=now() WHERE tenant_id=$1::uuid AND id=$2::uuid AND status='queued'`, tenantID, omrRunID)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ErrInvalidTransition
	}
	return nil
}

func (s *PostgresStore) RefreshScoringRun(ctx context.Context, tenantID, runID string) (ScoringRun, error) {
	tx, err := s.scoringRunDB().BeginTx(ctx, nil)
	if err != nil {
		return ScoringRun{}, err
	}
	defer tx.Rollback()
	run, err := s.refreshScoringRunTx(ctx, tx, tenantID, runID)
	if err != nil {
		return ScoringRun{}, err
	}
	return run, tx.Commit()
}

func (s *PostgresStore) refreshScoringRunTx(ctx context.Context, tx *sql.Tx, tenantID, runID string) (ScoringRun, error) {
	run, err := scanScoringRun(tx.QueryRowContext(ctx, scoringRunSelect+` WHERE tenant_id=$1::uuid AND id=$2::uuid AND deleted_at IS NULL FOR UPDATE`, tenantID, runID))
	if err != nil {
		return ScoringRun{}, err
	}
	if run.Status == "cancelling" || run.Status == "cancelled" {
		return run, nil
	}
	if err = refreshScoringItemsTx(ctx, tx, tenantID, runID); err != nil {
		return ScoringRun{}, err
	}
	if err = reconcileScoringAIReviewTasksTx(ctx, tx, tenantID, runID); err != nil {
		return ScoringRun{}, err
	}
	if err = reconcileBlockedScoringReviewTasksTx(ctx, tx, tenantID, runID); err != nil {
		return ScoringRun{}, err
	}
	var queued, review, failed, autoConfirmed, humanConfirmed int
	err = tx.QueryRowContext(ctx, `
SELECT
  (SELECT count(DISTINCT answer_segment_id) FROM (
     SELECT answer_segment_id FROM omr_run WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND status IN ('queued','processing','retryable_error') AND deleted_at IS NULL
     UNION SELECT answer_segment_id FROM scoring_run_item WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND processing_status IN ('waiting_dependency','queued','running','retry_wait')
   ) active),
  (SELECT count(DISTINCT pending.answer_segment_id) FROM (
     SELECT answer_segment_id FROM review_task WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND status IN ('pending','assigned','in_progress','returned') AND deleted_at IS NULL
     UNION ALL
     SELECT answer_segment_id FROM scoring_run_item WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND (decision_status IN ('suggestion_ready','review_needed','manual_only') OR processing_status IN ('blocked','superseded'))
     UNION ALL
     SELECT arb.answer_segment_id FROM arbitration_task arb JOIN double_mark_session dm ON dm.tenant_id=arb.tenant_id AND dm.id=arb.double_mark_session_id
       JOIN review_task rt ON rt.tenant_id=dm.tenant_id AND rt.id=dm.first_review_task_id
       WHERE arb.tenant_id=$1::uuid AND rt.scoring_run_id=$2::uuid AND arb.status IN ('pending','assigned') AND arb.deleted_at IS NULL
   ) pending),
  (SELECT count(DISTINCT answer_segment_id) FROM (
    SELECT answer_segment_id FROM omr_run WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND status='terminal_error' AND deleted_at IS NULL
    UNION SELECT answer_segment_id FROM scoring_run_item WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND processing_status='failed'
  ) failures),
  (SELECT count(*) FROM question_grade WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND source='rule_confirmed' AND is_current AND status='confirmed' AND deleted_at IS NULL),
  (SELECT count(*) FROM question_grade WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND source='human' AND is_current AND status='confirmed' AND deleted_at IS NULL)
`, tenantID, runID).Scan(&queued, &review, &failed, &autoConfirmed, &humanConfirmed)
	if err != nil {
		return ScoringRun{}, err
	}
	status := "processing"
	if run.TotalCount == 0 {
		status = "failed"
	} else if failed > 0 {
		status = "failed"
	} else if queued == 0 && review > 0 {
		status = "needs_review"
	} else if queued == 0 && review == 0 && autoConfirmed+humanConfirmed >= run.TotalCount {
		status = "completed"
	}
	// 恢复扫描可以重复到达。汇总无变化时保留原更新时间，同一次完成也保留原完成时间。
	if run.Status == status && run.QueuedCount == queued && run.ReviewCount == review && run.FailedCount == failed &&
		run.AutoConfirmedCount == autoConfirmed && run.HumanConfirmedCount == humanConfirmed &&
		(run.CompletedAt != nil) == (status == "completed") {
		return run, nil
	}
	return scanScoringRun(tx.QueryRowContext(ctx, `
UPDATE scoring_run
SET status=$3,queued_count=$4,review_count=$5,failed_count=$6,auto_confirmed_count=$7,human_confirmed_count=$8,
  completed_at=CASE WHEN $3='completed' THEN COALESCE(completed_at,now()) ELSE NULL END,updated_at=now()
WHERE tenant_id=$1::uuid AND id=$2::uuid
RETURNING `+scoringRunColumns, tenantID, runID, status, queued, review, failed, autoConfirmed, humanConfirmed))
}

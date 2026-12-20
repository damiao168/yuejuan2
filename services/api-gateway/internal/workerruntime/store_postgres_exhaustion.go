package workerruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const exhaustionReason = "max_attempts_exhausted"

// ExhaustedSourceTask 是一次候选扫描结果。来源边界、最终期限和任务状态仍须在事务内重新核对。
type ExhaustedSourceTask struct {
	TenantID, ID, SourceType, SourceID string
	ReadyAt                            time.Time
}

// ListExhaustedSourceTasks 同时拾取到期任务和旧版已终结但来源仍活跃的记录。
// 维护调用方才可跨租户扫描。条件只覆盖采集解码及主观题评分。
func (s *PostgresStore) ListExhaustedSourceTasks(ctx context.Context, after ExhaustedSourceTask, limit int) ([]ExhaustedSourceTask, error) {
	// 扫描按逾期时间翻页，锁冲突或坏记录不会长期挡住后续考试。
	var cursorTime any
	if after.ID != "" {
		cursorTime = after.ReadyAt
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT task.tenant_id::text,task.id::text,task.source_type,task.source_id::text,
       COALESCE(task.lease_expires_at,task.not_before,task.updated_at)
FROM agent_worker_task task
JOIN tenant ON tenant.id=task.tenant_id AND tenant.status='active' AND tenant.deleted_at IS NULL
WHERE task.paper_import_run_id IS NULL AND task.source_type IN ('capture_file','subjective_grading_run')
  AND (
    (
      task.attempt_count >= task.max_attempts AND (
        (task.status='queued' AND (task.not_before IS NULL OR task.not_before <= statement_timestamp()))
        OR (task.status IN ('leased','running') AND task.lease_expires_at <= statement_timestamp())
      )
    )
    OR (task.status='dead_letter' AND task.error_detail->>'reason'=$2)
  )
  AND (
    (task.source_type='capture_file' AND task.task_type='capture_file_decode' AND EXISTS(
      SELECT 1 FROM capture_file f
      JOIN capture_batch b ON b.tenant_id=f.tenant_id AND b.id=f.capture_batch_id
      WHERE f.tenant_id=task.tenant_id AND f.id=task.source_id AND f.deleted_at IS NULL
        AND f.status IN ('queued','processing') AND b.deleted_at IS NULL AND b.status NOT IN ('cancelled','completed')
    ))
    OR (task.source_type='subjective_grading_run' AND task.task_type='ai_grade' AND EXISTS(
      SELECT 1 FROM subjective_grading_run r
      LEFT JOIN subjective_grading_batch b ON b.tenant_id=r.tenant_id AND b.id=r.batch_id
      WHERE r.tenant_id=task.tenant_id AND r.id=task.source_id AND r.deleted_at IS NULL AND r.status IN ('queued','processing')
        AND (r.batch_id IS NULL OR (b.status<>'cancelled' AND b.deleted_at IS NULL))
    ))
  )
  AND NOT EXISTS(
    SELECT 1 FROM agent_worker_task newer
    WHERE newer.tenant_id=task.tenant_id AND newer.source_type=task.source_type AND newer.source_id=task.source_id
      AND newer.task_type=task.task_type AND (newer.created_at,newer.id)>(task.created_at,task.id)
  )
  AND ($3::timestamptz IS NULL OR (COALESCE(task.lease_expires_at,task.not_before,task.updated_at),task.id)>($3,NULLIF($4,'')::uuid))
ORDER BY COALESCE(task.lease_expires_at,task.not_before,task.updated_at), task.id LIMIT $1
`, limit, exhaustionReason, cursorTime, after.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []ExhaustedSourceTask
	for rows.Next() {
		var task ExhaustedSourceTask
		if err := rows.Scan(&task.TenantID, &task.ID, &task.SourceType, &task.SourceID, &task.ReadyAt); err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

// FinishExhaustedSourceTaskInTx 由来源协调器在持有业务行锁后调用。已被别的操作取得的任务留到下一轮，
// 避免和心跳、重入队形成相反锁序。无错误码表示任务不需处理。
func FinishExhaustedSourceTaskInTx(ctx context.Context, tx *sql.Tx, candidate ExhaustedSourceTask) (code string, attempts int, err error) {
	if tx == nil {
		return "", 0, ErrInvalidInput
	}
	task, err := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskColumns+`
FROM agent_worker_task task
WHERE tenant_id=$1 AND id=$2::uuid AND source_type=$3 AND source_id=$4::uuid AND paper_import_run_id IS NULL
  AND NOT EXISTS(
    SELECT 1 FROM agent_worker_task newer
    WHERE newer.tenant_id=task.tenant_id AND newer.source_type=task.source_type AND newer.source_id=task.source_id
      AND newer.task_type=task.task_type AND (newer.created_at,newer.id)>(task.created_at,task.id)
  )
FOR UPDATE SKIP LOCKED`, candidate.TenantID, candidate.ID, candidate.SourceType, candidate.SourceID))
	if errors.Is(err, ErrNotFound) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	if reservedRubricDraft(task.TaskType, task.QueueName, task.SourceType) {
		return "", 0, ErrSourceActivation
	}
	if task.Status == StatusDeadLetter && task.ErrorDetail["reason"] == exhaustionReason {
		switch task.ErrorCode {
		case "lease_expired", exhaustionReason:
			return task.ErrorCode, task.AttemptCount, nil
		default:
			return exhaustionReason, task.AttemptCount, nil
		}
	}
	now, err := databaseNow(ctx, tx)
	if err != nil {
		return "", 0, err
	}
	queued := task.Status == StatusQueued && (task.NotBefore == nil || !task.NotBefore.After(now))
	expired := (task.Status == StatusLeased || task.Status == StatusRunning) && task.LeaseExpiresAt != nil && !task.LeaseExpiresAt.After(now)
	if task.AttemptCount < task.MaxAttempts || (!queued && !expired) {
		return "", 0, nil
	}
	errorCode := exhaustionReason
	if task.Status == StatusLeased || task.Status == StatusRunning {
		errorCode = "lease_expired"
	}
	if err := deadLetterExhaustedTasksInTx(ctx, tx, []claimCandidate{{TenantID: task.TenantID, ID: task.ID, Status: task.Status}}, now); err != nil {
		return "", 0, err
	}
	return errorCode, task.AttemptCount, nil
}

// 调用方已持有任务行锁。关闭旧尝试和任务转入死信必须在同一事务提交。
func deadLetterExhaustedTasksInTx(ctx context.Context, tx *sql.Tx, candidates []claimCandidate, now time.Time) error {
	if len(candidates) == 0 {
		return nil
	}
	selected, err := json.Marshal(candidates)
	if err != nil {
		return err
	}
	// 存量任务可能缺少未结束的尝试记录，仍需结算任务，以免阻塞同一队列。
	_, err = tx.ExecContext(ctx, `
UPDATE agent_worker_task_attempt AS attempt
SET status = 'lease_expired', completed_at = $2, error_code = 'lease_expired',
  error_detail = jsonb_build_object('reason', $3::text)
FROM jsonb_to_recordset($1::jsonb) AS selected(tenant_id uuid, id uuid)
WHERE attempt.tenant_id = selected.tenant_id AND attempt.task_id = selected.id AND attempt.completed_at IS NULL
`, selected, now, exhaustionReason)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
UPDATE agent_worker_task AS task
SET status = 'dead_letter', max_attempts = GREATEST(task.max_attempts, task.attempt_count),
  lease_token = NULL, lease_expires_at = NULL, leased_by = NULL,
  error_code = CASE WHEN selected.status IN ('leased', 'running') THEN 'lease_expired' ELSE $3::text END,
  error_detail = jsonb_build_object('reason', $3::text),
  completed_at = $2, updated_at = $2, revision = task.revision + 1
FROM jsonb_to_recordset($1::jsonb) AS selected(tenant_id uuid, id uuid, status text)
WHERE task.tenant_id = selected.tenant_id AND task.id = selected.id
`, selected, now, exhaustionReason)
	return err
}

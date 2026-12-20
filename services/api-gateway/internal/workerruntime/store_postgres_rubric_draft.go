package workerruntime

import (
	"context"
	"database/sql"
	"time"
)

const (
	// RubricDraftTaskType、RubricDraftQueue 和 RubricDraftSourceType 专用于量规来源事务。
	RubricDraftTaskType   = "rubric_draft"
	RubricDraftQueue      = "rubric-draft"
	RubricDraftSourceType = "question_rubric_draft_job"

	rubricDraftResultSchema = "rubric-draft-receipt.v1"
)

// ClaimRubricDraftTaskInTx 在来源锁和执行槽已取得后领取指定任务，不接管过期租约。
// 锁冲突、尚未到期的退避和不可见的任务返回 ErrNotFound。调用方同时提交来源与领取回执。
func ClaimRubricDraftTaskInTx(ctx context.Context, tx *sql.Tx, tenantID, taskID string, input ClaimInput) (Task, error) {
	// 通用队列会将越界租期重置为 300 秒；这里拒绝配置错误，避免较长调用失去执行权。
	if tx == nil || tenantID == "" || taskID == "" || input.LeaseSeconds < 30 || input.LeaseSeconds > 3600 {
		return Task{}, ErrInvalidInput
	}
	input = normalizeClaimInput(input)
	if input.QueueName != RubricDraftQueue || validateClaimInput(input) != nil {
		return Task{}, ErrInvalidInput
	}
	input.Limit = 1
	candidate := claimCandidate{TenantID: tenantID, ID: taskID, Status: StatusQueued}
	err := tx.QueryRowContext(ctx, `
SELECT task.id::text
FROM agent_worker_task task
WHERE task.tenant_id=$1::uuid AND task.id=$2::uuid
  AND task.task_type=$3 AND task.queue_name=$4 AND task.source_type=$5
  AND task.status='queued' AND task.attempt_count<task.max_attempts
  AND (task.not_before IS NULL OR task.not_before<=statement_timestamp())
  AND EXISTS (SELECT 1 FROM tenant WHERE id=task.tenant_id AND status='active' AND deleted_at IS NULL)
FOR UPDATE OF task SKIP LOCKED`, tenantID, taskID, RubricDraftTaskType, RubricDraftQueue, RubricDraftSourceType).Scan(&candidate.ID)
	if err == sql.ErrNoRows {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, err
	}
	now, err := databaseNow(ctx, tx)
	if err != nil {
		return Task{}, err
	}
	tasks, err := leaseClaimCandidates(ctx, tx, []claimCandidate{candidate}, input, now)
	if err != nil {
		return Task{}, err
	}
	return tasks[0], nil
}

// SettleRubricDraftTaskInTx 在同一事务结算运行时回执和领域任务。取消尚未领取的任务不需要租约。
// 只有确认上游明确拒绝本次调用、且仍有剩余次数时，调用方才可传入退避时间重新排队。
func SettleRubricDraftTaskInTx(ctx context.Context, tx *sql.Tx, tenantID, taskID, leaseToken, status, errorCode string, retryAt time.Time) (Task, error) {
	switch status {
	case StatusSucceeded:
		if errorCode != "" || !retryAt.IsZero() {
			return Task{}, ErrInvalidInput
		}
	case StatusFailed, StatusCancelled:
		if !retryAt.IsZero() {
			return Task{}, ErrInvalidInput
		}
	case StatusQueued:
		if retryAt.IsZero() || errorCode == "" {
			return Task{}, ErrInvalidInput
		}
	default:
		return Task{}, ErrInvalidTransition
	}
	task, now, err := lockRubricDraftSettlement(ctx, tx, tenantID, taskID)
	if err != nil {
		return Task{}, err
	}
	attemptStatus := status
	if task.Status == StatusQueued && status == StatusCancelled && leaseToken == "" {
		attemptStatus = ""
	} else {
		if task.Status != StatusLeased && task.Status != StatusRunning {
			return Task{}, ErrInvalidTransition
		}
		if err := validateTaskLeaseAt(task, leaseToken, now); err != nil {
			return Task{}, err
		}
	}
	if status == StatusQueued {
		if task.AttemptCount >= task.MaxAttempts {
			return Task{}, ErrInvalidTransition
		}
		attemptStatus = StatusFailed
	}
	return writeRubricDraftSettlement(ctx, tx, task, status, attemptStatus, errorCode, retryAt, now)
}

// ExpireRubricDraftTaskInTx 由来源恢复流程在持锁时关闭已过期的尝试。
// 模型调用可能已经产生费用，因此过期处理只能结算，不能创建新的尝试。
func ExpireRubricDraftTaskInTx(ctx context.Context, tx *sql.Tx, tenantID, taskID, leaseToken, status string) (Task, error) {
	if status != StatusFailed && status != StatusCancelled {
		return Task{}, ErrInvalidTransition
	}
	task, now, err := lockRubricDraftSettlement(ctx, tx, tenantID, taskID)
	if err != nil {
		return Task{}, err
	}
	if task.Status != StatusLeased && task.Status != StatusRunning {
		return Task{}, ErrInvalidTransition
	}
	if leaseToken == "" || leaseToken != task.LeaseToken {
		return Task{}, ErrLeaseMismatch
	}
	if task.LeaseExpiresAt == nil || task.LeaseExpiresAt.After(now) {
		return Task{}, ErrInvalidTransition
	}
	return writeRubricDraftSettlement(ctx, tx, task, status, "lease_expired", "lease_expired", time.Time{}, now)
}

func lockRubricDraftSettlement(ctx context.Context, tx *sql.Tx, tenantID, taskID string) (Task, time.Time, error) {
	if tx == nil || tenantID == "" || taskID == "" {
		return Task{}, time.Time{}, ErrInvalidInput
	}
	task, err := getTaskForUpdate(ctx, tx, tenantID, taskID)
	if err != nil {
		return Task{}, time.Time{}, err
	}
	if task.TaskType != RubricDraftTaskType || task.QueueName != RubricDraftQueue || task.SourceType != RubricDraftSourceType {
		return Task{}, time.Time{}, ErrInvalidTransition
	}
	now, err := databaseNow(ctx, tx)
	return task, now, err
}

func writeRubricDraftSettlement(ctx context.Context, tx *sql.Tx, task Task, status, attemptStatus, errorCode string, retryAt, now time.Time) (Task, error) {
	if attemptStatus != "" {
		updated, err := tx.ExecContext(ctx, `
UPDATE agent_worker_task_attempt
SET status=$5,completed_at=$6,error_code=NULLIF($7,''),error_detail='{}'
WHERE tenant_id=$1::uuid AND task_id=$2::uuid AND attempt_no=$3 AND lease_token=$4 AND completed_at IS NULL`,
			task.TenantID, task.ID, task.AttemptCount, task.LeaseToken, attemptStatus, now, errorCode)
		if err != nil {
			return Task{}, err
		}
		count, err := updated.RowsAffected()
		if err != nil {
			return Task{}, err
		}
		if count != 1 {
			return Task{}, ErrConflict
		}
	}
	var availableAt any
	if !retryAt.IsZero() {
		availableAt = retryAt
	}
	// 通用任务仅保存结算回执。实际量规建议和原始模型输出留在领域表。
	var schema, hash string
	if status == StatusSucceeded {
		schema = rubricDraftResultSchema
		var err error
		hash, err = ResultPayloadHash(schema, map[string]any{"stored_in_source": true})
		if err != nil {
			return Task{}, err
		}
	}
	return scanTask(tx.QueryRowContext(ctx, `
UPDATE agent_worker_task
SET status=$3,not_before=$4,lease_token=NULL,lease_expires_at=NULL,leased_by=NULL,
    error_code=NULLIF($5,''),error_detail='{}',
    result=CASE WHEN $3='succeeded' THEN '{"stored_in_source":true}'::jsonb ELSE '{}'::jsonb END,
    completed_at=CASE WHEN $3='queued' THEN NULL ELSE $6::timestamptz END,
    cancelled_at=CASE WHEN $3='cancelled' THEN $6::timestamptz ELSE NULL END,
    result_schema_version=NULLIF($7,''),result_payload_hash=NULLIF($8,''),updated_at=$6,revision=revision+1
WHERE tenant_id=$1::uuid AND id=$2::uuid
RETURNING `+taskColumns, task.TenantID, task.ID, status, availableAt, errorCode, now, schema, hash))
}

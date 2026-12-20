package workerruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

func (s *PostgresStore) Claim(ctx context.Context, tenantID string, input ClaimInput) ([]Task, error) {
	return s.claim(ctx, tenantID, false, input)
}

func (s *PostgresStore) ClaimAcrossTenants(ctx context.Context, platformTenantID string, input ClaimInput) ([]Task, error) {
	return s.claim(ctx, platformTenantID, true, input)
}

func (s *PostgresStore) claim(ctx context.Context, heartbeatTenantID string, acrossTenants bool, input ClaimInput) ([]Task, error) {
	input = normalizeClaimInput(input)
	if validateClaimInput(input) != nil {
		return nil, ErrInvalidInput
	}
	if input.QueueName == RubricDraftQueue {
		return nil, ErrSourceActivation
	}
	pool := s.db
	if acrossTenants && heartbeatTenantID != "" && s.maintenanceRequired {
		user, ok := auth.UserFromContext(ctx)
		if !ok || !auth.IsPlatformWorker(user) || user.TenantID != heartbeatTenantID ||
			!workerIdentityAllows(user, input.QueueName, input.WorkerService) {
			return nil, ErrInvalidInput
		}
		// 跨租户领取和尝试回执使用同一维护事务。独立进程的空租户入口沿用已有维护上下文。
		var err error
		pool, ctx, err = s.crossTenantDB(ctx)
		if err != nil {
			return nil, err
		}
	}
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	dbNow, err := databaseNow(ctx, tx)
	if err != nil {
		return nil, err
	}
	// 进程所属执行器不为发布心跳而冒充租户。外部平台 worker 仍提供真实租户 ID。
	if heartbeatTenantID != "" {
		if err := upsertWorkerHeartbeat(ctx, tx, WorkerHeartbeat{
			TenantID: heartbeatTenantID, WorkerService: input.WorkerService, WorkerInstanceID: input.WorkerInstanceID,
			QueueName: input.QueueName, LastSeenAt: dbNow, Metadata: map[string]any{"state": "polling"},
		}); err != nil {
			return nil, err
		}
	} else if !acrossTenants {
		return nil, ErrInvalidInput
	}
	var tenantScope any = heartbeatTenantID
	if acrossTenants && heartbeatTenantID == "" {
		// 即使 OR 的跨租户分支为 true，传入空字符串仍使 PostgreSQL 将 $1 转为 uuid。
		// NULL 让进程所属执行器保持不绑定租户，并避免无效 uuid 转换。
		tenantScope = nil
	}
	// 先锁定并结算通用耗尽任务，再独立选取可领取任务；耗尽项不占领取名额。
	exhausted, err := lockClaimCandidates(ctx, tx, tenantScope, acrossTenants, input, dbNow, true)
	if err != nil {
		return nil, err
	}
	if err := deadLetterExhaustedTasksInTx(ctx, tx, exhausted, dbNow); err != nil {
		return nil, err
	}
	claimable, err := lockClaimCandidates(ctx, tx, tenantScope, acrossTenants, input, dbNow, false)
	if err != nil {
		return nil, err
	}
	tasks, err := leaseClaimCandidates(ctx, tx, claimable, input, dbNow)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return tasks, nil
}

type claimCandidate struct {
	TenantID   string `json:"tenant_id"`
	ID         string `json:"id"`
	Status     string `json:"status"`
	LeaseToken string `json:"lease_token,omitempty"`
}

func lockClaimCandidates(ctx context.Context, tx *sql.Tx, tenantScope any, acrossTenants bool, input ClaimInput, dbNow time.Time, exhausted bool) ([]claimCandidate, error) {
	predicate := `AND attempt_count < max_attempts`
	if exhausted {
		// 这些来源的恢复流程先锁业务记录，再锁任务，和正常失败回执保持一致。
		predicate = `AND attempt_count >= max_attempts
  AND paper_import_run_id IS NULL
  AND NOT ((task_type='capture_file_decode' AND source_type='capture_file')
    OR (task_type='ai_grade' AND source_type='subjective_grading_run'))`
	}
	rows, err := tx.QueryContext(ctx, `
SELECT tenant_id::text, id::text, status
FROM agent_worker_task
WHERE ($5 OR tenant_id = $1)
  AND (NOT $5 OR tenant_id IN (
    SELECT id FROM tenant WHERE status = 'active' AND deleted_at IS NULL
  ))
  AND queue_name = $2
  AND task_type<>$6 AND source_type<>$7
  AND (
    (status = 'queued' AND (not_before IS NULL OR not_before <= $4))
    OR (status IN ('leased', 'running') AND lease_expires_at < $4)
  )
  `+predicate+`
ORDER BY priority ASC, created_at ASC, id ASC
LIMIT $3
FOR UPDATE SKIP LOCKED
`, tenantScope, input.QueueName, input.Limit, dbNow, acrossTenants, RubricDraftTaskType, RubricDraftSourceType)
	if err != nil {
		return nil, err
	}
	// 下一批写入前关闭结果集。行锁由事务持有，写入失败时随事务一起回滚。
	defer rows.Close()
	candidates := make([]claimCandidate, 0, input.Limit)
	for rows.Next() {
		var item claimCandidate
		if err := rows.Scan(&item.TenantID, &item.ID, &item.Status); err != nil {
			return nil, err
		}
		candidates = append(candidates, item)
	}
	return candidates, rows.Err()
}

func leaseClaimCandidates(ctx context.Context, tx *sql.Tx, candidates []claimCandidate, input ClaimInput, dbNow time.Time) ([]Task, error) {
	out := make([]Task, 0, len(candidates))
	if len(candidates) == 0 {
		return out, nil
	}
	hasExpired := false
	for i := range candidates {
		candidates[i].LeaseToken = newLeaseToken()
		hasExpired = hasExpired || candidates[i].Status == StatusLeased || candidates[i].Status == StatusRunning
	}
	selected, err := json.Marshal(candidates)
	if err != nil {
		return nil, err
	}
	// 接管过期租约时先关闭旧尝试。处于 queued 的任务保留已有尝试记录。
	if hasExpired {
		if _, err := tx.ExecContext(ctx, `
UPDATE agent_worker_task_attempt AS attempt
SET status = 'lease_expired', completed_at = $2, error_code = 'lease_expired'
FROM jsonb_to_recordset($1::jsonb) AS selected(tenant_id uuid, id uuid, status text)
WHERE attempt.tenant_id = selected.tenant_id AND attempt.task_id = selected.id
  AND attempt.completed_at IS NULL AND selected.status IN ('leased', 'running')
`, selected, dbNow); err != nil {
			return nil, err
		}
	}
	expires := dbNow.Add(time.Duration(input.LeaseSeconds) * time.Second)
	// 尝试回执使用已更新的计数和令牌。缺少任何回执都回滚整批，返回顺序沿用选取任务时的排序。
	rows, err := tx.QueryContext(ctx, `
WITH leased AS (
  UPDATE agent_worker_task AS task
  SET status = 'leased', attempt_count = task.attempt_count + 1, not_before = NULL,
    lease_token = selected.lease_token, lease_expires_at = $2, leased_by = $3,
    worker_service = $4, worker_instance_id = $5, updated_at = $6, revision = task.revision + 1
  FROM jsonb_to_recordset($1::jsonb) AS selected(tenant_id uuid, id uuid, lease_token text)
  WHERE task.tenant_id = selected.tenant_id AND task.id = selected.id
    AND task.attempt_count < task.max_attempts
  RETURNING task.*
), receipts AS (
  INSERT INTO agent_worker_task_attempt (
    tenant_id, task_id, attempt_no, worker_service, worker_instance_id, lease_token, status, started_at
  )
  SELECT tenant_id, id, attempt_count, worker_service, worker_instance_id, lease_token, 'leased', updated_at
  FROM leased
  RETURNING tenant_id, task_id
)
SELECT `+taskColumns+`
FROM leased
WHERE EXISTS (
  SELECT 1 FROM receipts WHERE receipts.tenant_id = leased.tenant_id AND receipts.task_id = leased.id
)
ORDER BY leased.priority ASC, leased.created_at ASC, leased.id ASC
`, selected, expires, input.WorkerService+":"+input.WorkerInstanceID, input.WorkerService, input.WorkerInstanceID, dbNow)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) != len(candidates) {
		return nil, ErrNotFound
	}
	return out, nil
}

func (s *PostgresStore) Heartbeat(ctx context.Context, tenantID string, taskID string, input HeartbeatInput) (Task, error) {
	input = normalizeHeartbeatInput(input)
	if input.LeaseToken == "" || input.WorkerService == "" || input.WorkerInstanceID == "" || (input.State != "" && input.State != StatusRunning) {
		return Task{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	task, err := getTaskForUpdate(ctx, tx, tenantID, taskID)
	if err != nil {
		return Task{}, err
	}
	if reservedRubricDraft(task.TaskType, task.QueueName, task.SourceType) {
		return Task{}, ErrSourceActivation
	}
	// 等待任务行锁期间租约可能到期；取得锁后才采样本次心跳的实际数据库时间。
	dbNow, err := databaseNow(ctx, tx)
	if err != nil {
		return Task{}, err
	}
	if err := validateTaskLeaseAt(task, input.LeaseToken, dbNow); err != nil {
		return Task{}, err
	}
	if task.Status != StatusLeased && task.Status != StatusRunning {
		return Task{}, ErrInvalidTransition
	}
	if task.WorkerService != input.WorkerService || task.WorkerInstanceID != input.WorkerInstanceID {
		return Task{}, ErrLeaseMismatch
	}
	// 先验证进度可回读，再更新租约和尝试记录。心跳元数据使用同一份进度快照。
	progressJSON, err := json.Marshal(input.Progress)
	if err != nil {
		return Task{}, ErrInvalidInput
	}
	metadataValue, err := decodeTaskObject(progressJSON)
	if err != nil {
		return Task{}, ErrInvalidInput
	}
	metadataValue["state"] = StatusRunning
	expires := dbNow.Add(time.Duration(input.LeaseSeconds) * time.Second)
	row := tx.QueryRowContext(ctx, `
UPDATE agent_worker_task
SET status = 'running', started_at = COALESCE(started_at, $3),
  lease_expires_at = $4, progress = $5, updated_at = $3, revision = revision + 1
WHERE tenant_id = $1 AND id = $2::uuid
RETURNING `+taskColumns, tenantID, taskID, dbNow, expires, progressJSON)
	task, err = scanTask(row)
	if err != nil {
		return Task{}, err
	}
	// 续租必须同时更新当前未结束的尝试。尝试缺失或已经结束时，回滚任务和本次心跳。
	attemptResult, err := tx.ExecContext(ctx, `
UPDATE agent_worker_task_attempt
SET status = 'running', heartbeat_at = $4
WHERE tenant_id = $1 AND task_id = $2::uuid AND attempt_no = $3 AND completed_at IS NULL
`, tenantID, taskID, task.AttemptCount, dbNow)
	if err != nil {
		return Task{}, err
	}
	if rows, rowsErr := attemptResult.RowsAffected(); rowsErr != nil || rows != 1 {
		if rowsErr != nil {
			return Task{}, rowsErr
		}
		return Task{}, ErrConflict
	}
	if err := upsertWorkerHeartbeat(ctx, tx, WorkerHeartbeat{
		TenantID: tenantID, WorkerService: input.WorkerService, WorkerInstanceID: input.WorkerInstanceID,
		QueueName: task.QueueName, LastSeenAt: dbNow, Metadata: metadataValue,
	}); err != nil {
		return Task{}, err
	}
	return task, tx.Commit()
}

// 心跳时间由调用方的数据库时钟提供，与任务租约使用同一时刻；提交或回滚由该事务负责。
func upsertWorkerHeartbeat(ctx context.Context, tx *sql.Tx, heartbeat WorkerHeartbeat) error {
	metadata, err := json.Marshal(heartbeat.Metadata)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO agent_worker_heartbeat (tenant_id, worker_service, worker_instance_id, queue_name, last_seen_at, metadata)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (tenant_id, worker_service, worker_instance_id, queue_name)
DO UPDATE SET last_seen_at = EXCLUDED.last_seen_at, metadata = EXCLUDED.metadata
`, heartbeat.TenantID, heartbeat.WorkerService, heartbeat.WorkerInstanceID, heartbeat.QueueName, heartbeat.LastSeenAt, metadata)
	return err
}

// AuthorizeLease 和领取、续租都使用数据库时钟；恰好到期的租约已失效。
func (s *PostgresStore) AuthorizeLease(ctx context.Context, taskID string, leaseToken string, workerService string, workerInstanceID string) (Task, error) {
	if taskID == "" || leaseToken == "" || workerService == "" || workerInstanceID == "" {
		return Task{}, ErrInvalidInput
	}
	pool, ctx, err := s.leaseAuthorizationDB(ctx)
	if err != nil {
		return Task{}, err
	}
	row := pool.QueryRowContext(ctx, `
SELECT `+taskColumns+`
FROM agent_worker_task
WHERE id=$1::uuid
  AND tenant_id IN (SELECT id FROM tenant WHERE status='active' AND deleted_at IS NULL)
  AND task_type<>$5 AND queue_name<>$6 AND source_type<>$7
  AND lease_token=$2
  AND worker_service=$3
  AND worker_instance_id=$4
  AND status IN ('leased','running')
  AND lease_expires_at > clock_timestamp()
`, taskID, leaseToken, workerService, workerInstanceID, RubricDraftTaskType, RubricDraftQueue, RubricDraftSourceType)
	task, err := scanTask(row)
	if errors.Is(err, ErrNotFound) {
		return Task{}, ErrLeaseMismatch
	}
	return task, err
}

func getTaskForUpdate(ctx context.Context, tx *sql.Tx, tenantID string, taskID string) (Task, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM agent_worker_task WHERE tenant_id = $1 AND id = $2::uuid FOR UPDATE`, tenantID, taskID)
	return scanTask(row)
}

// 租约判断和新到期时间共用一次实际数据库时钟采样；验证旧租约须在取得任务锁后读取。
// 领取轮询的采样用于筛选候选，不代表已验证某个旧租约。
// transaction_timestamp 固定在事务开始，不能判断等锁结束后的租约是否已经到期。
func databaseNow(ctx context.Context, tx *sql.Tx) (time.Time, error) {
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return time.Time{}, err
	}
	return now.UTC(), nil
}

func validateTaskLeaseAt(task Task, token string, now time.Time) error {
	if token == "" || task.LeaseToken != token {
		return ErrLeaseMismatch
	}
	// 与执行能力授权保持同一排他边界；恰好到期时已经没有继续写入的租约。
	if task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.After(now) {
		return ErrLeaseExpired
	}
	return nil
}

package paper

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

// 运行时任务和业务建议同事务创建。来源 ID、队列及幂等键共同绑定这次生成。
const rubricDraftRuntimeJoin = `
JOIN agent_worker_task t ON t.tenant_id=j.tenant_id AND t.task_type='rubric_draft'
  AND t.idempotency_key='rubric-draft:'||j.id::text AND t.source_id=j.id
  AND t.queue_name='rubric-draft' AND t.source_type='question_rubric_draft_job'`

type rubricDraftCandidate struct {
	tenantID, examID, jobID, taskID string
	createdAt                       time.Time
}

const rubricDraftCandidatePage = 32

func scanRubricDraftCandidates(rows *sql.Rows) ([]rubricDraftCandidate, error) {
	defer rows.Close()
	var candidates []rubricDraftCandidate
	for rows.Next() {
		var candidate rubricDraftCandidate
		if err := rows.Scan(&candidate.tenantID, &candidate.examID, &candidate.jobID, &candidate.taskID, &candidate.createdAt); err != nil {
			return nil, err
		}
		candidates = append(candidates, candidate)
	}
	return candidates, rows.Err()
}

func rubricDraftTaskID(ctx context.Context, tx *sql.Tx, tenantID, jobID string) (string, error) {
	var runtimeID string
	err := tx.QueryRowContext(ctx, `SELECT t.id::text FROM question_rubric_draft_job j`+rubricDraftRuntimeJoin+`
WHERE j.tenant_id=$1 AND j.id=$2`, tenantID, jobID).Scan(&runtimeID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrConflict
	}
	return runtimeID, err
}

func (s *PostgresStore) claimRubricDraftJob(ctx context.Context, lease time.Duration, id string) (*rubricDraftJobRecord, error) {
	if err := s.cleanupExpiredRubricDraftJobs(ctx); err != nil {
		return nil, err
	}
	var cursor rubricDraftCandidate
	for {
		candidates, err := s.queuedRubricDraftCandidates(ctx, id, cursor)
		if err != nil {
			return nil, err
		}
		for _, candidate := range candidates {
			record, err := s.claimRubricDraftCandidate(ctx, candidate, lease)
			if record != nil || err != nil {
				return record, err
			}
		}
		if len(candidates) < rubricDraftCandidatePage {
			return nil, nil
		}
		cursor = candidates[len(candidates)-1]
	}
}

func (s *PostgresStore) queuedRubricDraftCandidates(ctx context.Context, id string, after rubricDraftCandidate) ([]rubricDraftCandidate, error) {
	// 每个考试取最早的一条。某场考试持锁时，其他考试仍能领取，且不需要为同一场考试重复尝试。
	var cursorTime any
	if after.jobID != "" {
		cursorTime = after.createdAt
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT tenant_id::text,exam_id::text,id::text,task_id::text,created_at
FROM (
  SELECT DISTINCT ON (j.tenant_id,j.exam_id) j.tenant_id,j.exam_id,j.id,t.id AS task_id,j.created_at
  FROM question_rubric_draft_job j`+rubricDraftRuntimeJoin+`
  JOIN tenant ON tenant.id=j.tenant_id AND tenant.status='active' AND tenant.deleted_at IS NULL
  JOIN exam e ON e.tenant_id=j.tenant_id AND e.id=j.exam_id
  LEFT JOIN exam_session parent ON parent.tenant_id=e.tenant_id AND parent.id=e.exam_session_id
  WHERE j.status='queued' AND j.available_at<=statement_timestamp()
    AND t.status='queued' AND t.attempt_count<t.max_attempts
    AND (t.not_before IS NULL OR t.not_before<=statement_timestamp())
    AND (NULLIF($1,'')::uuid IS NULL OR j.id=NULLIF($1,'')::uuid)
    AND e.deleted_at IS NULL AND e.archived_at IS NULL AND e.status<>'archived'
    AND COALESCE(parent.archived_at IS NULL AND parent.status<>'archived',true)
    AND EXISTS (
      SELECT 1 FROM rubric_draft_execution_slot AS slots
      WHERE (NOT j.local_model OR slots.slot=1)
        AND NOT EXISTS (SELECT 1 FROM question_rubric_draft_job AS occupied WHERE occupied.execution_slot=slots.slot)
    )
  ORDER BY j.tenant_id,j.exam_id,j.created_at,j.id
) candidates
WHERE $2::timestamptz IS NULL OR (created_at,id)>($2,NULLIF($3,'')::uuid)
ORDER BY created_at,id LIMIT $4`, id, cursorTime, after.jobID, rubricDraftCandidatePage)
	if err != nil {
		return nil, err
	}
	return scanRubricDraftCandidates(rows)
}

func (s *PostgresStore) claimRubricDraftCandidate(ctx context.Context, candidate rubricDraftCandidate, lease time.Duration) (*rubricDraftJobRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// 归档触发器要求考试锁在任务行之前。该锁按考试取得，繁忙时放弃本候选。
	mutable, err := tryLockRubricDraftExam(ctx, tx, candidate.tenantID, candidate.examID)
	if err != nil || !mutable {
		return nil, err
	}
	record, err := scanRubricDraftJob(tx.QueryRowContext(ctx, `SELECT `+rubricDraftJobColumns+`
FROM question_rubric_draft_job WHERE tenant_id=$1 AND exam_id=$2 AND id=$3 AND status='queued'
AND available_at<=clock_timestamp() FOR UPDATE SKIP LOCKED`, candidate.tenantID, candidate.examID, candidate.jobID))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	slot, err := reserveRubricDraftSlot(ctx, tx, record.Local)
	if err != nil || slot == 0 {
		return nil, err
	}
	task, err := workerruntime.ClaimRubricDraftTaskInTx(ctx, tx, candidate.tenantID, candidate.taskID, workerruntime.ClaimInput{
		QueueName: workerruntime.RubricDraftQueue, WorkerService: workerruntime.RubricDraftQueue,
		WorkerInstanceID: s.rubricDraftWorker, Limit: 1, LeaseSeconds: int(lease / time.Second),
	})
	if errors.Is(err, workerruntime.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if task.LeaseExpiresAt == nil || task.AttemptCount != record.Job.Attempt+1 {
		return nil, ErrConflict
	}
	record.Job.Status, record.Job.UpdatedAt, record.Job.Attempt = "running", task.UpdatedAt, task.AttemptCount
	record.LeaseToken, record.LeaseUntil = task.LeaseToken, *task.LeaseExpiresAt
	payload, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE question_rubric_draft_job SET status='running',payload=$2,lease_token=$3,lease_until=$4,
updated_at=$5,execution_slot=$6 WHERE id=$1`, record.Job.ID, payload, record.LeaseToken, record.LeaseUntil, task.UpdatedAt, slot)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &record, nil
}

func reserveRubricDraftSlot(ctx context.Context, tx *sql.Tx, local bool) (int, error) {
	// 旧任务按数据库约束使用槽 1 并结算为过期。新任务可占用任何槽，槽 1 最后选用。
	// 行锁只持有到提交，任务占用由唯一键持久化。
	var slot int
	err := tx.QueryRowContext(ctx, `
SELECT slots.slot FROM rubric_draft_execution_slot AS slots
WHERE (NOT $1 OR slots.slot=1)
  AND NOT EXISTS (SELECT 1 FROM question_rubric_draft_job AS occupied WHERE occupied.execution_slot=slots.slot)
ORDER BY (slots.slot=1),slots.slot LIMIT 1 FOR UPDATE OF slots SKIP LOCKED`, local).Scan(&slot)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	// 槽行未被更新，上一领取可能刚释放行锁。用新快照复核该领取是否已经占用槽。
	var occupied bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM question_rubric_draft_job WHERE execution_slot=$1)`, slot).Scan(&occupied)
	if occupied {
		return 0, err
	}
	return slot, err
}

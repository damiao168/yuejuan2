package paper

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const rubricDraftJobColumns = `payload,status,lease_token,lease_until,available_at,updated_at`

func scanRubricDraftJob(scanner interface{ Scan(...any) error }, extra ...any) (rubricDraftJobRecord, error) {
	var record rubricDraftJobRecord
	var payload []byte
	var status, token string
	var lease sql.NullTime
	var available, updated time.Time
	err := scanner.Scan(append([]any{&payload, &status, &token, &lease, &available, &updated}, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return record, ErrNotFound
	}
	if err != nil {
		return record, err
	}
	if err = json.Unmarshal(payload, &record); err != nil {
		return record, err
	}
	record.Job.Status, record.Job.UpdatedAt = status, updated
	record.LeaseToken, record.LeaseUntil, record.AvailableAt = token, lease.Time, available
	return record, nil
}

func (s *PostgresStore) createRubricDraftJob(ctx context.Context, record rubricDraftJobRecord, regenerate bool) (RubricDraftJob, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RubricDraftJob{}, err
	}
	defer tx.Rollback()
	stage, archived, err := lockRubricDraftExamTx(ctx, tx, record.TenantID, record.Job.ExamID)
	if err != nil {
		return RubricDraftJob{}, err
	}
	if archived || (stage != "draft" && stage != "configured") {
		return RubricDraftJob{}, ErrExamFrozen
	}
	// 教师的 20 条排队额度横跨考试。锁定该教师的账户行，同一教师的去重、计数和入队一起提交。
	var actor string
	err = tx.QueryRowContext(ctx, `SELECT id::text FROM app_user WHERE tenant_id=$1 AND id=$2 FOR NO KEY UPDATE`, record.TenantID, record.ActorID).Scan(&actor)
	if errors.Is(err, sql.ErrNoRows) {
		return RubricDraftJob{}, ErrNotFound
	}
	if err != nil {
		return RubricDraftJob{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+rubricDraftJobColumns+` FROM question_rubric_draft_job WHERE tenant_id=$1 AND actor_id=$2 AND (question_id=$3 OR request_id=$4) ORDER BY created_at DESC`, record.TenantID, record.ActorID, record.Job.QuestionID, record.Job.RequestID)
	if err != nil {
		return RubricDraftJob{}, err
	}
	defer rows.Close()
	var records []rubricDraftJobRecord
	for rows.Next() {
		item, scanErr := scanRubricDraftJob(rows)
		if scanErr != nil {
			rows.Close()
			return RubricDraftJob{}, scanErr
		}
		records = append(records, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return RubricDraftJob{}, err
	}
	if existing, findErr := existingRubricDraftJob(records, record, regenerate); existing != nil || findErr != nil {
		if existing != nil {
			return *existing, tx.Commit()
		}
		return RubricDraftJob{}, findErr
	}
	var waiting int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM question_rubric_draft_job WHERE tenant_id=$1 AND actor_id=$2 AND status='queued'`, record.TenantID, record.ActorID).Scan(&waiting); err != nil {
		return RubricDraftJob{}, err
	}
	if waiting >= rubricDraftQueueLimit {
		return RubricDraftJob{}, ErrRubricDraftQueueFull
	}
	payload, err := json.Marshal(record)
	if err != nil {
		return RubricDraftJob{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO question_rubric_draft_job(id,tenant_id,actor_id,exam_id,question_id,request_id,fingerprint,status,local_model,payload,available_at,created_at,updated_at) VALUES($1,$2,$3,$4,$5,$6,$7,'queued',$8,$9,$10,$10,$10)`, record.Job.ID, record.TenantID, record.ActorID, record.Job.ExamID, record.Job.QuestionID, record.Job.RequestID, record.Fingerprint, record.Local, payload, record.Job.CreatedAt)
	if err != nil {
		return RubricDraftJob{}, err
	}
	// 运行时只保存考试引用，建议、权限快照和模型信息仍由量规领域表保管。
	_, err = workerruntime.CreateTaskInTx(ctx, tx, record.TenantID, record.ActorID, workerruntime.CreateTaskInput{
		TaskType: workerruntime.RubricDraftTaskType, QueueName: workerruntime.RubricDraftQueue,
		SourceType: workerruntime.RubricDraftSourceType, SourceID: record.Job.ID,
		Payload: map[string]any{"exam_id": record.Job.ExamID}, PayloadSchemaVersion: "rubric-draft.v1",
		IdempotencyKey: "rubric-draft:" + record.Job.ID, MaxAttempts: 3, RetryBackoffSeconds: 5,
	})
	if err != nil {
		return RubricDraftJob{}, err
	}
	return record.Job, tx.Commit()
}

func (s *PostgresStore) listRubricDraftJobs(ctx context.Context, tenantID, actorID, examID string) ([]RubricDraftJob, error) {
	// 活跃任务优先，总数最多 100 条；单个用户的等待额度加并发上限小于这个窗口。
	rows, err := s.db.QueryContext(ctx, `SELECT `+rubricDraftJobColumns+` FROM question_rubric_draft_job WHERE tenant_id=$1 AND actor_id=$2 AND exam_id=$3 ORDER BY (status IN ('queued','running','cancelling')) DESC,created_at DESC LIMIT 100`, tenantID, actorID, examID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []RubricDraftJob{}
	for rows.Next() {
		record, err := scanRubricDraftJob(rows)
		if err != nil {
			return nil, err
		}
		record.Job.Result = nil
		items = append(items, record.Job)
	}
	return items, rows.Err()
}

func (s *PostgresStore) getRubricDraftJob(ctx context.Context, tenantID, actorID, examID, id string) (rubricDraftJobRecord, error) {
	// 单条查询同时读取任务和归档状态。轮询使用同一个已提交快照，不占用归档或任务写入所用的锁。
	var archived bool
	row := s.db.QueryRowContext(ctx, `
SELECT j.payload,j.status,j.lease_token,j.lease_until,j.available_at,j.updated_at,
  e.archived_at IS NOT NULL OR e.status='archived'
    OR COALESCE(parent.archived_at IS NOT NULL OR parent.status='archived',false)
FROM question_rubric_draft_job j
JOIN exam e ON e.tenant_id=j.tenant_id AND e.id=j.exam_id
LEFT JOIN exam_session parent ON parent.tenant_id=e.tenant_id AND parent.id=e.exam_session_id
WHERE j.tenant_id=$1 AND j.actor_id=$2 AND j.exam_id=$3 AND j.id=$4 AND e.deleted_at IS NULL`, tenantID, actorID, examID, id)
	record, err := scanRubricDraftJob(row, &archived)
	if err != nil {
		return record, err
	}
	if archived {
		record.Job.Status, record.Job.Result, record.Job.Error = "stale", nil, "考试已归档，不能采用该建议"
	}
	return record, nil
}

func (s *PostgresStore) cancelRubricDraftJob(ctx context.Context, tenantID, actorID, examID, id string) (RubricDraftJob, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RubricDraftJob{}, err
	}
	defer tx.Rollback()
	_, archived, err := lockRubricDraftExamTx(ctx, tx, tenantID, examID)
	if err != nil {
		return RubricDraftJob{}, err
	}
	if archived {
		return RubricDraftJob{}, ErrExamFrozen
	}
	record, err := scanRubricDraftJob(tx.QueryRowContext(ctx, `SELECT `+rubricDraftJobColumns+`
FROM question_rubric_draft_job WHERE tenant_id=$1 AND actor_id=$2 AND exam_id=$3 AND id=$4 FOR UPDATE`, tenantID, actorID, examID, id))
	if err != nil {
		return RubricDraftJob{}, err
	}
	switch record.Job.Status {
	case "queued":
		runtimeID, err := rubricDraftTaskID(ctx, tx, tenantID, id)
		if err != nil {
			return RubricDraftJob{}, err
		}
		if _, err = workerruntime.SettleRubricDraftTaskInTx(ctx, tx, tenantID, runtimeID, "", workerruntime.StatusCancelled, "", time.Time{}); err != nil {
			return RubricDraftJob{}, err
		}
		record.Job.Status = "cancelled"
	case "running":
		// 取消运行任务只禁止采用结果。调用返回前保留占位，连续取消也不能增加付费并发。
		record.Job.Status = "cancelling"
	}
	if err := tx.QueryRowContext(ctx, `UPDATE question_rubric_draft_job SET status=$3,updated_at=clock_timestamp()
WHERE tenant_id=$1 AND id=$2 RETURNING updated_at`, tenantID, id, record.Job.Status).Scan(&record.Job.UpdatedAt); err != nil {
		return RubricDraftJob{}, err
	}
	return record.Job, tx.Commit()
}

func (s *PostgresStore) finishRubricDraftJob(ctx context.Context, record rubricDraftJobRecord, status string, result *MathRubricDraftResponse, message string, retryAt time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, archived, err := lockRubricDraftExamTx(ctx, tx, record.TenantID, record.Job.ExamID)
	if err != nil {
		return err
	}
	if archived {
		return ErrExamFrozen
	}
	current, err := scanRubricDraftJob(tx.QueryRowContext(ctx, `SELECT `+rubricDraftJobColumns+` FROM question_rubric_draft_job WHERE tenant_id=$1 AND id=$2 AND lease_token=$3 AND status IN ('running','cancelling') FOR UPDATE`, record.TenantID, record.Job.ID, record.LeaseToken))
	if errors.Is(err, ErrNotFound) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	// now() 固定在事务开始时。若等待写锁期间租约到期，必须拒绝该执行者的回调。
	var finishedAt time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&finishedAt); err != nil {
		return err
	}
	if !finishedAt.Before(current.LeaseUntil) {
		return ErrConflict
	}
	if current.Job.Status == "cancelling" {
		status, result, message = "cancelled", nil, ""
		// 取消优先于模型限流后的重试，结算时一并清除待重试时间。
		retryAt = time.Time{}
	}
	runtimeID, err := rubricDraftTaskID(ctx, tx, record.TenantID, record.Job.ID)
	if err != nil {
		return err
	}
	runtimeStatus, errorCode := status, ""
	switch status {
	case "stale":
		runtimeStatus, errorCode = workerruntime.StatusCancelled, "rubric_draft_stale"
	case "queued":
		errorCode = "rubric_draft_rate_limited"
	case "failed":
		errorCode = "rubric_draft_failed"
	}
	// 同一事务结算运行时尝试、业务建议和并发占位。一笔写失败时仍保留原租约与占位。
	_, err = workerruntime.SettleRubricDraftTaskInTx(ctx, tx, record.TenantID, runtimeID, record.LeaseToken, runtimeStatus, errorCode, retryAt)
	if errors.Is(err, workerruntime.ErrLeaseExpired) || errors.Is(err, workerruntime.ErrLeaseMismatch) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	current.Job.Status, current.Job.Result, current.Job.Error = status, result, message
	current.LeaseToken, current.LeaseUntil = "", time.Time{}
	payload, err := json.Marshal(current)
	if err != nil {
		return err
	}
	if retryAt.IsZero() {
		retryAt = finishedAt
	}
	_, err = tx.ExecContext(ctx, `UPDATE question_rubric_draft_job SET status=$2,payload=$3,lease_token='',lease_until=NULL,
execution_slot=NULL,available_at=$4,updated_at=$5 WHERE id=$1`, record.Job.ID, status, payload, retryAt, finishedAt)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) staleRubricDraftJob(ctx context.Context, tenantID, actorID, examID, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, archived, err := lockRubricDraftExamTx(ctx, tx, tenantID, examID)
	if err != nil {
		return err
	}
	if archived {
		return tx.Commit()
	}
	_, err = tx.ExecContext(ctx, `UPDATE question_rubric_draft_job SET status='stale',payload=jsonb_set(jsonb_set(payload,'{Job,result}','null'::jsonb),'{Job,error}',to_jsonb('题目、答案、细则或模型已变更，请重新生成'::text)),updated_at=now() WHERE tenant_id=$1 AND actor_id=$2 AND exam_id=$3 AND id=$4 AND status='succeeded'`, tenantID, actorID, examID, id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

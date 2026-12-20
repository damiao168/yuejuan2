package capture

import (
	"context"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

// SubmitRegistrationFailureCommand 与配准成功和重试共用运行行锁。
// 页面或批次写入失败时，任务及尝试回滚，原租约仍可重试。
func (s *PostgresStore) SubmitRegistrationFailureCommand(ctx context.Context, tenantID, runID string, input RegistrationFailureInput, _ workerruntime.Store) (RegistrationRun, string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RegistrationRun{}, "", err
	}
	defer tx.Rollback()
	current, err := scanRegistrationRun(tx.QueryRowContext(ctx, `SELECT `+registrationColumns+` FROM page_registration_run WHERE tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL FOR UPDATE`, tenantID, runID))
	if err != nil {
		return RegistrationRun{}, "", err
	}
	if current.RuntimeTaskID != input.TaskID {
		return RegistrationRun{}, "", workerruntime.ErrConflict
	}
	if current.ProcessingStatus != "processing" && current.ProcessingStatus != "retryable_error" {
		return RegistrationRun{}, "", ErrInvalidTransition
	}
	task, err := workerruntime.FailTaskInTx(ctx, tx, tenantID, input.TaskID, registrationFailureRuntimeInput(input))
	if err != nil {
		return RegistrationRun{}, "", err
	}
	if task.SourceType != "page_registration_run" || task.SourceID != runID {
		return RegistrationRun{}, "", workerruntime.ErrConflict
	}
	out, err := s.applyRegistrationFailureInTx(ctx, tx, tenantID, runID, input.ErrorCode, input.ErrorDetail, task.Status == workerruntime.StatusQueued)
	if err != nil {
		return RegistrationRun{}, "", err
	}
	return out, task.Status, tx.Commit()
}

// SubmitRegistrationFailureCommand 在领域锁内完成运行时失败，再更新当前配准记录。
func (s *MemoryStore) SubmitRegistrationFailureCommand(ctx context.Context, tenantID, runID string, input RegistrationFailureInput, runtime workerruntime.Store) (RegistrationRun, string, error) {
	atomic, ok := runtime.(*workerruntime.MemoryStore)
	if !ok {
		return RegistrationRun{}, "", ErrInvalidTransition
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.registrations[runID]
	if !ok {
		return RegistrationRun{}, "", ErrNotFound
	}
	if current.RuntimeTaskID != input.TaskID {
		return RegistrationRun{}, "", workerruntime.ErrConflict
	}
	if current.ProcessingStatus != "processing" && current.ProcessingStatus != "retryable_error" {
		return RegistrationRun{}, "", ErrInvalidTransition
	}
	var out RegistrationRun
	var status string
	err := atomic.RunAtomic(func(tx *workerruntime.MemoryTx) error {
		task, err := tx.Get(ctx, tenantID, input.TaskID)
		if err != nil {
			return err
		}
		if task.SourceType != "page_registration_run" || task.SourceID != runID {
			return workerruntime.ErrConflict
		}
		task, err = tx.Fail(ctx, tenantID, input.TaskID, registrationFailureRuntimeInput(input))
		if err != nil {
			return err
		}
		status = task.Status
		out, err = s.applyRegistrationFailureLocked(runID, input.ErrorCode, status == workerruntime.StatusQueued)
		return err
	})
	return out, status, err
}

func registrationFailureRuntimeInput(input RegistrationFailureInput) workerruntime.FailInput {
	return workerruntime.FailInput{
		LeaseToken: input.LeaseToken, Retryable: input.Retryable, ErrorCode: input.ErrorCode,
		ErrorDetail: input.ErrorDetail, DurationMS: input.DurationMS,
	}
}

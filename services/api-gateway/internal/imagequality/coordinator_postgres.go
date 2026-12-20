package imagequality

import (
	"context"
	"database/sql"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/submission"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

// 创建质量运行记录和 Worker Runtime 任务必须同一事务提交，避免出现有运行记录却没有可执行任务。
func (s *PostgresStore) CreateRunsWithTasks(ctx context.Context, tenantID, actorID string, input CreateRunsInput) ([]Run, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	runs, err := createRunsInTx(ctx, tx, tenantID, input)
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		if _, err = workerruntime.CreateTaskInTx(ctx, tx, tenantID, actorID, qualityRuntimeCreateInput(run)); err != nil {
			return nil, err
		}
	}
	return runs, tx.Commit()
}

func qualityRuntimeCreateInput(run Run) workerruntime.CreateTaskInput {
	return workerruntime.CreateTaskInput{
		TaskType: "image_quality", QueueName: "image-quality", SourceType: "image_quality_run", SourceID: run.ID,
		IdempotencyKey: "image-quality-run:" + run.ID, PayloadSchemaVersion: "image-quality.v1",
		Payload: map[string]any{
			"run_id": run.ID, "submission_id": run.SubmissionID, "submission_page_id": run.SubmissionPageID,
			"page_no": run.PageNo, "source_file_asset_id": run.SourceFileAssetID, "source_sha256": run.SourceSHA256,
			"download_url": run.DownloadURL, "profile_name": run.ProfileName, "profile_version": run.ProfileVersion,
			"profile_config_hash": run.ProfileConfigHash, "metric_schema_version": run.MetricSchemaVersion,
			"report_schema_version": run.ReportSchemaVersion,
		},
		MaxAttempts: 3, RetryBackoffSeconds: 30,
	}
}

// 来源和运行时始终按同一顺序加锁。已成功的同一租约只读取旧回执，首次结果与页面状态共同提交。
func (s *PostgresStore) SubmitResultCommand(ctx context.Context, tenantID, actorID, runID string, input ResultInput) (Run, bool, error) {
	if err := validateResultInput(input); err != nil {
		return Run{}, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, false, err
	}
	defer tx.Rollback()
	run, err := s.getRunForUpdate(ctx, tx, tenantID, runID)
	if err != nil {
		return Run{}, false, err
	}
	task, err := lockQualityCompletionTask(ctx, tx, tenantID, runID, input)
	if err != nil {
		return Run{}, false, err
	}
	if task.Status == workerruntime.StatusSucceeded {
		response, err := replayQualityResult(ctx, tx, task, run, input)
		return response, true, err
	}
	run, err = completeLockedQualityRun(ctx, tx, run, input)
	if err != nil {
		return Run{}, false, err
	}
	if run.ProcessingStatus == ProcessingCompleted {
		err = applyQualityResult(ctx, tx, run, actorID, task, input)
	} else {
		errorCode := run.ErrorCode
		if errorCode == "" {
			errorCode = "image_quality_processing_failed"
		}
		_, err = workerruntime.FailTaskInTx(ctx, tx, tenantID, task.ID, workerruntime.FailInput{
			LeaseToken: input.LeaseToken, Retryable: run.ProcessingStatus == ProcessingRetryableError,
			ErrorCode: errorCode, ErrorDetail: run.ErrorDetail, DurationMS: input.DurationMS,
		})
	}
	if err != nil {
		return Run{}, false, err
	}
	return run, false, tx.Commit()
}

func lockQualityCompletionTask(ctx context.Context, tx *sql.Tx, tenantID, runID string, input ResultInput) (workerruntime.Task, error) {
	capability, scoped := workerruntime.TaskCapabilityFromContext(ctx)
	var runtimeTaskID string
	if scoped {
		runtimeTaskID = capability.ID
	} else {
		// 内部恢复调用可直接传租约。HTTP 路由使用作用域已经绑定的任务，避免选中来源的其他任务。
		err := tx.QueryRowContext(ctx, `SELECT id::text FROM agent_worker_task
WHERE tenant_id=$1 AND source_type='image_quality_run' AND source_id=$2::uuid
ORDER BY created_at DESC LIMIT 1`, tenantID, runID).Scan(&runtimeTaskID)
		if errors.Is(err, sql.ErrNoRows) {
			return workerruntime.Task{}, workerruntime.ErrNotFound
		}
		if err != nil {
			return workerruntime.Task{}, err
		}
	}
	task, err := workerruntime.LockTaskForCompletionInTx(ctx, tx, tenantID, runtimeTaskID, input.LeaseToken)
	if err != nil {
		return workerruntime.Task{}, err
	}
	if task.SourceType != "image_quality_run" || task.SourceID != runID || task.AttemptCount != input.AttemptNo ||
		(scoped && (capability.TenantID != task.TenantID || capability.LeaseToken != task.LeaseToken ||
			capability.AttemptCount != task.AttemptCount || (capability.Status == workerruntime.StatusSucceeded && task.Status != workerruntime.StatusSucceeded) ||
			capability.WorkerService != task.WorkerService || capability.WorkerInstanceID != task.WorkerInstanceID)) {
		return workerruntime.Task{}, workerruntime.ErrLeaseMismatch
	}
	return task, nil
}

func applyQualityResult(ctx context.Context, tx *sql.Tx, run Run, actorID string, task workerruntime.Task, input ResultInput) error {
	_, projected, projectionErr := submission.ApplyPageQualityProjectionInTx(ctx, tx, run.TenantID, submission.ApplyPageQualityInput{
		SubmissionID: run.SubmissionID, PageID: run.SubmissionPageID, LatestQualityRunID: run.ID,
		SourceFileAssetID:     run.SourceFileAssetID,
		NormalizedFileAssetID: run.NormalizedFileAssetID, QualityStatus: run.QualityStatus,
		QualityIssues: toSubmissionIssues(run.QualityIssues),
	})
	if projectionErr != nil {
		return projectionErr
	}
	linked := false
	var captureErr error
	if projected {
		linked, captureErr = capture.ApplyQualityOutcomeInTx(ctx, tx, run.TenantID, run.SubmissionPageID, run.QualityStatus)
	}
	if captureErr != nil {
		return captureErr
	}
	if linked && run.QualityStatus == QualityPassed {
		if _, err := capture.QueueSubmissionPagesInTx(ctx, tx, run.TenantID, run.SubmissionID, actorID); err != nil && !errors.Is(err, capture.ErrInvalidTransition) {
			return err
		}
	}
	return saveQualityResult(ctx, tx, task, run, input)
}

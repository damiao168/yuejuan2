package imagequality

import (
	"context"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type runtimeClaim struct {
	task workerruntime.Task
	job  ClaimedJob
}

// ClaimRuntimeTasks 向通用认领入口返回已激活的画质任务。旧入口共用相同租约签发和来源校验。
func (h *Handler) ClaimRuntimeTasks(ctx context.Context, user auth.User, input workerruntime.ClaimInput) ([]workerruntime.Task, error) {
	if h.runtime == nil {
		return nil, workerruntime.ErrSourceActivation
	}
	claims, err := h.claimRuntimeJobs(ctx, user, input)
	if err != nil {
		return nil, err
	}
	tasks := make([]workerruntime.Task, 0, len(claims))
	for _, claim := range claims {
		tasks = append(tasks, claim.task)
	}
	return tasks, nil
}

func (h *Handler) claimRuntimeJobs(ctx context.Context, user auth.User, input workerruntime.ClaimInput) ([]runtimeClaim, error) {
	claim := h.runtime.Claim
	if auth.IsPlatformWorker(user) {
		claim = h.runtime.ClaimAcrossTenants
	}
	tasks, err := claim(ctx, user.TenantID, input)
	if err != nil {
		return nil, err
	}
	claims := make([]runtimeClaim, 0, len(tasks))
	for _, task := range tasks {
		claim, err := h.activateRuntimeJob(qualityTaskUserContext(ctx, user, task.TenantID), task, input.LeaseSeconds)
		if err != nil {
			return nil, err
		}
		if claim.task.ID != "" {
			claims = append(claims, claim)
		}
	}
	return claims, nil
}

func (h *Handler) activateRuntimeJob(ctx context.Context, task workerruntime.Task, leaseSeconds int) (runtimeClaim, error) {
	if task.LeaseExpiresAt == nil {
		return runtimeClaim{}, nil
	}
	if task.TaskType != "image_quality" || task.SourceType != "image_quality_run" {
		h.failActivation(ctx, task, "quality_source_invalid", false)
		return runtimeClaim{}, nil
	}
	// 先写入来源运行的租约并读取答卷；同步心跳和来源租约后，任务才可交给 Worker 下载及写回。
	run, err := h.store.LeaseRun(ctx, task.TenantID, task.SourceID, task.WorkerInstanceID, task.LeaseToken, *task.LeaseExpiresAt, task.AttemptCount)
	if err != nil {
		h.failActivation(ctx, task, "source_lease_failed", true)
		return runtimeClaim{}, nil
	}
	submissionItem, err := h.submissions.Get(ctx, task.TenantID, run.SubmissionID)
	if err != nil {
		h.failActivation(ctx, task, "quality_submission_not_found", false)
		return runtimeClaim{}, nil
	}
	// 画质运行只存答题页 ID，页码取自已核实的答卷；原图和哈希仍以该次运行冻结的来源为准。
	pageNo := 0
	for _, page := range submissionItem.Pages {
		if page.ID == run.SubmissionPageID {
			pageNo = page.PageNo
			break
		}
	}
	if pageNo <= 0 {
		h.failActivation(ctx, task, "quality_submission_page_not_found", false)
		return runtimeClaim{}, nil
	}
	heartbeatTask, err := h.runtime.Heartbeat(ctx, task.TenantID, task.ID, workerruntime.HeartbeatInput{
		LeaseToken: task.LeaseToken, WorkerService: task.WorkerService, WorkerInstanceID: task.WorkerInstanceID,
		State: workerruntime.StatusRunning, LeaseSeconds: leaseSeconds,
	})
	if err != nil {
		return runtimeClaim{}, err
	}
	if heartbeatTask.LeaseExpiresAt == nil {
		return runtimeClaim{}, workerruntime.ErrInvalidTransition
	}
	run, err = h.store.RenewLease(ctx, task.TenantID, run.ID, task.WorkerInstanceID, task.LeaseToken, *heartbeatTask.LeaseExpiresAt, task.AttemptCount)
	if err != nil {
		h.failActivation(ctx, task, "source_lease_renewal_failed", true)
		return runtimeClaim{}, nil
	}
	run.PageNo = pageNo
	downloadURL := "/api/v1/files/" + run.SourceFileAssetID + "/download"
	job := ClaimedJob{
		RuntimeTaskID: task.ID, ExamID: submissionItem.ExamID, RunID: run.ID, SubmissionID: run.SubmissionID, SubmissionPageID: run.SubmissionPageID,
		PageNo: run.PageNo, SourceFileAssetID: run.SourceFileAssetID, SourceSHA256: run.SourceSHA256,
		DownloadURL: downloadURL, LeaseToken: task.LeaseToken, LeaseExpiresAt: *heartbeatTask.LeaseExpiresAt, AttemptNo: task.AttemptCount,
		Profile: Profile{Name: run.ProfileName, Version: run.ProfileVersion, ConfigHash: run.ProfileConfigHash, MetricSchemaVersion: run.MetricSchemaVersion, ReportSchemaVersion: run.ReportSchemaVersion},
	}
	// 上传需要答卷所属考试。认领响应从已核实的来源补齐，持久任务 payload 仍用于后续能力授权。
	heartbeatTask.Payload = qualityRuntimeCreateInput(run).Payload
	heartbeatTask.Payload["exam_id"] = job.ExamID
	heartbeatTask.Payload["download_url"] = downloadURL
	return runtimeClaim{task: heartbeatTask, job: job}, nil
}

func (h *Handler) failActivation(ctx context.Context, task workerruntime.Task, code string, retryable bool) {
	_, _ = h.runtime.Fail(ctx, task.TenantID, task.ID, workerruntime.FailInput{
		LeaseToken: task.LeaseToken, Retryable: retryable, ErrorCode: code, ErrorDetail: map[string]any{"source_type": task.SourceType},
	})
}

func qualityTaskUserContext(ctx context.Context, user auth.User, tenantID string) context.Context {
	// 平台身份只用于跨租户认领。取得任务后以来源租户读写，平台用户 ID 不进入外租户记录。
	if tenantID != user.TenantID {
		user.TenantID, user.ID, user.TenantCode = tenantID, "", ""
	}
	return auth.WithUser(ctx, user)
}

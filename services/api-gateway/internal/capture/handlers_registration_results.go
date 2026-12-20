package capture

import (
	"errors"
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

func (h *Handler) ProcessSubmissionPages(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	runs, err := h.store.QueueSubmissionPages(r.Context(), user.TenantID, r.PathValue("id"), user.ID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "submission.pages_processing_started", "submission", r.PathValue("id"), "queue page registration and segment crops")
	httpx.JSON(w, http.StatusAccepted, map[string]any{"runs": runs})
}

func (h *Handler) ListRegistrationRuns(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	limit, after, ok := capturePagination(w, r)
	if !ok {
		return
	}
	runs, err := h.store.ListRegistrationRuns(r.Context(), user.TenantID, r.PathValue("id"), after, limit+1)
	if err != nil {
		writeError(w, r, err)
		return
	}
	hasMore := len(runs) > limit
	nextCursor := ""
	if hasMore {
		runs = runs[:limit]
		last := runs[limit-1]
		nextCursor = pagination.Encode(last.CreatedAt, last.ID)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"runs": runs, "next_cursor": nextCursor, "has_more": hasMore})
}

func (h *Handler) GetProcessingSummary(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	out, err := h.store.GetProcessingSummary(r.Context(), user.TenantID, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

func (h *Handler) ConfirmRegistration(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input RegistrationDecisionInput
	if !decodeStrict(w, r, &input) {
		return
	}
	out, err := h.store.ConfirmRegistration(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input.Reason)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "page.registration_confirmed", "page_registration_run", out.ID, input.Reason)
	httpx.JSON(w, http.StatusOK, map[string]any{"run": out})
}

func (h *Handler) RetryRegistration(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	run, err := h.store.GetRegistrationRun(r.Context(), user.TenantID, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	task, err := h.runtime.Get(r.Context(), user.TenantID, run.RuntimeTaskID)
	if err != nil {
		writeRuntimeError(w, r, err)
		return
	}
	coordinator, ok := h.store.(RegistrationRetryStore)
	if !ok {
		httpx.Error(w, r, http.StatusServiceUnavailable, "capture_command_unavailable", "atomic registration retry is unavailable")
		return
	}
	if _, err = coordinator.RetryRegistrationTask(r.Context(), user.TenantID, run.ID, task.ID, h.runtime); err != nil {
		writeRuntimeError(w, r, err)
		return
	}
	out, err := h.store.GetRegistrationRun(r.Context(), user.TenantID, run.ID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "page.registration_retried", "page_registration_run", out.ID, "manual retry")
	httpx.JSON(w, http.StatusAccepted, map[string]any{"run": out})
}

func (h *Handler) CompleteRegistration(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	runID := r.PathValue("runId")
	var input RegistrationResultInput
	if !decodeStrict(w, r, &input) || !requireCaptureResultLease(w, r, input.TaskID, input.LeaseToken) {
		return
	}
	direct, err := registrationDirectResult(input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	run, err := h.store.GetRegistrationRun(r.Context(), user.TenantID, runID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	task, err := h.runtime.Get(r.Context(), user.TenantID, input.TaskID)
	if err != nil || task.SourceType != "page_registration_run" || task.SourceID != runID || run.RuntimeTaskID != task.ID {
		httpx.Error(w, r, http.StatusConflict, "registration_task_mismatch", "worker task does not belong to this registration run")
		return
	}
	// 直传资产和共享裁图只在结果事务中可读。旧代理仍用原有资产与模板校验。
	if !direct && !h.validateLegacyRegistrationAssets(w, r, user.TenantID, run, task.Payload, input) {
		return
	}
	coordinator, ok := h.store.(RegistrationResultCommandStore)
	if !ok {
		httpx.Error(w, r, http.StatusServiceUnavailable, "capture_command_unavailable", "atomic capture completion is unavailable")
		return
	}
	out, applied, err := coordinator.SubmitRegistrationResultCommand(r.Context(), user.TenantID, runID, input, h.runtime)
	if err != nil {
		// 对象锁忙不改变 Worker 租约；409 会被 Worker 解释为本次尝试已失去所有权。
		if errors.Is(err, files.ErrUploadReceiptObjectBusy) {
			httpx.Error(w, r, http.StatusServiceUnavailable, "registration_upload_object_unavailable", "registration upload object is temporarily unavailable")
			return
		}
		writeCaptureCompletionError(w, r, err)
		return
	}
	if applied {
		h.auditAction(r, "page.registration_completed", "page_registration_run", out.ID, "materialize registered page and segment crops")
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"run": out})
}

func (h *Handler) validateLegacyRegistrationAssets(w http.ResponseWriter, r *http.Request, tenantID string, run RegistrationRun,
	payload map[string]any, input RegistrationResultInput) bool {
	source, err := h.files.Get(r.Context(), tenantID, run.SourceFileAssetID)
	if err != nil || source.ExamID == "" {
		httpx.Error(w, r, http.StatusConflict, "registration_source_invalid", "registration source asset is missing")
		return false
	}
	registered, err := h.files.Get(r.Context(), tenantID, input.RegisteredFileAssetID)
	if err != nil || registered.ExamID != source.ExamID || registered.HashSHA256 != input.RegisteredSHA256 {
		httpx.Error(w, r, http.StatusBadRequest, "registered_asset_invalid", "registered page asset is missing, has a different hash, or belongs to another exam")
		return false
	}
	for _, segment := range input.Segments {
		asset, assetErr := h.files.Get(r.Context(), tenantID, segment.FileAssetID)
		if assetErr != nil || asset.ExamID != source.ExamID || asset.HashSHA256 != segment.SHA256 {
			httpx.Error(w, r, http.StatusBadRequest, "segment_crop_asset_invalid", "segment crop is missing, has a different hash, or belongs to another exam")
			return false
		}
	}
	if err := h.validateGradingGroupAssets(r.Context(), tenantID, source.ExamID, "answer_segment_crop", run.ID, payload, input.Segments); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "registration_grading_group_invalid", "shared grading crop does not match the frozen template or current registration")
		return false
	}
	return true
}

func (h *Handler) FailRegistration(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	runID := r.PathValue("runId")
	var input RegistrationFailureInput
	if !decodeStrict(w, r, &input) || !requireCaptureResultLease(w, r, input.TaskID, input.LeaseToken) {
		return
	}
	run, err := h.store.GetRegistrationRun(r.Context(), user.TenantID, runID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	task, err := h.runtime.Get(r.Context(), user.TenantID, input.TaskID)
	if err != nil || task.SourceType != "page_registration_run" || task.SourceID != runID || run.RuntimeTaskID != task.ID {
		httpx.Error(w, r, http.StatusConflict, "registration_task_mismatch", "worker task does not belong to this registration run")
		return
	}
	coordinator, ok := h.store.(RegistrationFailureCommandStore)
	if !ok {
		httpx.Error(w, r, http.StatusServiceUnavailable, "capture_command_unavailable", "atomic registration failure is unavailable")
		return
	}
	out, taskStatus, err := coordinator.SubmitRegistrationFailureCommand(r.Context(), user.TenantID, runID, input, h.runtime)
	if err != nil {
		writeWorkerCommandError(w, r, err)
		return
	}
	h.auditAction(r, "page.registration_failed", "page_registration_run", runID, input.ErrorCode)
	httpx.JSON(w, http.StatusOK, map[string]any{"run": out, "task_status": taskStatus})
}

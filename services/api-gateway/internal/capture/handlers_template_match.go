package capture

import (
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func (h *Handler) CompleteTemplateMatch(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	runID := r.PathValue("runId")
	var input TemplateMatchResultInput
	if !decodeStrict(w, r, &input) || !requireCaptureResultLease(w, r, input.TaskID, input.LeaseToken) {
		return
	}
	run, err := h.store.GetTemplateMatchRun(r.Context(), user.TenantID, runID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	task, err := h.runtime.Get(r.Context(), user.TenantID, input.TaskID)
	if err != nil || task.SourceType != "page_template_match_run" || task.SourceID != runID || run.RuntimeTaskID != task.ID {
		httpx.Error(w, r, http.StatusConflict, "template_match_task_mismatch", "worker task does not belong to this template match run")
		return
	}
	coordinator, ok := h.store.(TemplateMatchResultCommandStore)
	if !ok {
		httpx.Error(w, r, http.StatusServiceUnavailable, "capture_command_unavailable", "atomic template match completion is unavailable")
		return
	}
	out, registrations, applied, err := coordinator.SubmitTemplateMatchResultCommand(r.Context(), user.TenantID, runID, input, h.runtime)
	if err != nil {
		writeWorkerCommandError(w, r, err)
		return
	}
	if applied {
		h.auditAction(r, "page.template_matched", "page_template_match_run", out.ID, out.Decision)
	}
	httpx.JSON(w, http.StatusOK, templateMatchResultResponse{Run: out, RegistrationRuns: registrations})
}

func (h *Handler) FailTemplateMatch(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	runID := r.PathValue("runId")
	var input TemplateMatchFailureInput
	if !decodeStrict(w, r, &input) {
		return
	}
	run, err := h.store.GetTemplateMatchRun(r.Context(), user.TenantID, runID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	task, err := h.runtime.Get(r.Context(), user.TenantID, input.TaskID)
	if err != nil || task.SourceType != "page_template_match_run" || task.SourceID != runID || run.RuntimeTaskID != task.ID {
		httpx.Error(w, r, http.StatusConflict, "template_match_task_mismatch", "worker task does not belong to this template match run")
		return
	}
	var out TemplateMatchRun
	var taskStatus string
	if transactional, ok := h.store.(TransactionalTemplateMatchStore); ok {
		out, taskStatus, err = transactional.SubmitTemplateMatchFailureCommand(r.Context(), user.TenantID, runID, input)
	} else {
		var updatedTask workerruntime.Task
		updatedTask, err = h.runtime.Fail(r.Context(), user.TenantID, input.TaskID, workerruntime.FailInput{LeaseToken: input.LeaseToken, Retryable: input.Retryable, ErrorCode: input.ErrorCode, ErrorDetail: input.ErrorDetail, DurationMS: input.DurationMS})
		if err == nil {
			taskStatus = updatedTask.Status
			out, err = h.store.ApplyTemplateMatchFailure(r.Context(), user.TenantID, runID, input.ErrorCode, input.ErrorDetail, updatedTask.Status == workerruntime.StatusQueued)
		}
	}
	if err != nil {
		writeWorkerCommandError(w, r, err)
		return
	}
	h.auditAction(r, "page.template_match_failed", "page_template_match_run", out.ID, input.ErrorCode)
	httpx.JSON(w, http.StatusOK, map[string]any{"run": out, "task_status": taskStatus})
}

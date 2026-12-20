package subjective

import (
	"errors"
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

const (
	subjectiveWorkerUnavailable = "subjective worker runtime is unavailable"
)

func (h *Handler) CompleteWorker(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	if h.runtime == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "subjective_worker_unavailable", subjectiveWorkerUnavailable)
		return
	}
	var input WorkerResultInput
	if !decodeJSON(w, r, &input) {
		return
	}
	completed, err := h.workerResultService().Apply(r.Context(), user.TenantID, user.ID, r.PathValue("runId"), input)
	var rejection *recordedWorkerRejection
	var prepareError *workerResultPrepareError
	switch {
	case errors.As(err, &rejection):
		status := http.StatusBadRequest
		switch rejection.code {
		case "math_human_review_required":
			status = http.StatusUnprocessableEntity
		case "math_evidence_version_conflict":
			status = http.StatusConflict
		}
		writeRecordedWorkerRejection(w, rejection.prepared, rejection.input, rejection.code, status, rejection.cause)
	case errors.As(err, &prepareError):
		h.writeWorkerPrepareError(w, r, prepareError.cause)
	default:
		h.writeWorkerCompletion(w, r, completed, err)
	}
}

func (h *Handler) writeWorkerCompletion(w http.ResponseWriter, r *http.Request, completed WorkerCompletionResult, err error) {
	if err != nil {
		if errors.Is(err, ErrWorkerCompletionRejected) {
			httpx.Error(w, r, http.StatusConflict, "subjective_task_completion_rejected", "subjective worker lease or result is no longer valid")
		} else {
			writeStoreError(w, r, err)
		}
		return
	}
	if completed.Applied {
		h.auditAction(r, "subjective.worker_completed", "subjective_grading_run", completed.Run.ID, "complete subjective worker result")
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"run": completed.Run, "grade": completed.Grade, "task": completed.Task})
}

// 旧结果回调原子记录了失败后才返回标记，防止调用方重复结算同一次尝试。
func writeRecordedWorkerRejection(w http.ResponseWriter, prepared WorkerExecutionContext, input WorkerResultInput, code string, status int, cause error) {
	payload := map[string]any{}
	if code == "math_human_review_required" || code == "math_evidence_unavailable" {
		payload = mathReviewPayload(prepared.Context, input.Output)
	}
	kind := "schema_invalid"
	if errors.Is(cause, ErrMathHumanReviewRequired) || isMathRevisionConflict(cause) {
		kind = "evidence_invalid"
	}
	payload["error"] = httpx.ErrorBody{Code: code, Message: "AI 建议未完成，请继续人工评分"}
	payload["execution_diagnostics"] = diagnosticsFromOutput(input.Output, kind)
	payload["task_failure_recorded"] = true
	payload["retryable"] = false
	w.Header().Set(httpx.ErrorCodeHeader, code)
	httpx.JSON(w, status, payload)
}

func (h *Handler) FailWorker(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	if h.runtime == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "subjective_worker_unavailable", subjectiveWorkerUnavailable)
		return
	}
	var input WorkerFailureInput
	if !decodeJSON(w, r, &input) {
		return
	}
	result, err := h.workerCompletionService().Fail(r.Context(), user.TenantID, r.PathValue("runId"), input)
	if err != nil {
		if errors.Is(err, ErrWorkerTaskMismatch) {
			httpx.Error(w, r, http.StatusConflict, "subjective_task_mismatch", "worker task does not belong to this subjective grading run")
		} else if errors.Is(err, ErrWorkerFailureRejected) {
			httpx.Error(w, r, http.StatusConflict, "subjective_task_failure_rejected", "subjective worker lease or failure is no longer valid")
		} else {
			writeStoreError(w, r, err)
		}
		return
	}
	h.auditAction(r, "subjective.worker_failed", "subjective_grading_run", result.Run.ID, input.ErrorCode)
	httpx.JSON(w, http.StatusOK, map[string]any{"run": result.Run, "task": result.Task})
}

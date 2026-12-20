package capture

import (
	"net/http"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestRegistrationHTTPFailureRetryRejectsPreviousWorkerLease(t *testing.T) {
	store, runtime := NewMemoryStore(), workerruntime.NewMemoryStore()
	task := remediationMemoryRuntimeTask(t, runtime, "page_registration_run", "run")
	store.batches["batch"] = Batch{ID: "batch", TenantID: "tenant", Status: "processing"}
	store.pages["page"] = Page{ID: "page", TenantID: "tenant", CaptureBatchID: "batch"}
	store.registrations["run"] = RegistrationRun{ID: "run", CapturePageID: "page", RuntimeTaskID: task.ID, ProcessingStatus: "processing"}
	audit := &collectionAuditRecorder{}
	handler := NewHandler(store, nil, nil, runtime, audit)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /worker/registrations/{runId}/fail", handler.FailRegistration)
	mux.HandleFunc("POST /registrations/{id}/retry", handler.RetryRegistration)
	const failPath = "/worker/registrations/run/fail"
	const retryPath = "/registrations/run/retry"
	type response struct {
		Run        RegistrationRun
		TaskStatus string `json:"task_status"`
	}
	failure := RegistrationFailureInput{TaskID: task.ID, LeaseToken: task.LeaseToken, ErrorCode: "alignment_failed", DurationMS: 12}
	first := captureWorkflowJSON[response](t, captureWorkflowRequest(t, mux, "POST", failPath, captureWorkflowBody(t, failure), nil, nil), http.StatusOK)
	if first.TaskStatus != workerruntime.StatusFailed || first.Run.ProcessingStatus != "terminal_error" || first.Run.ErrorCode != failure.ErrorCode {
		t.Fatalf("terminal failure was not reflected in both records: %+v", first)
	}
	failedTask, err := runtime.Get(t.Context(), "tenant", task.ID)
	if err != nil || failedTask.Status != workerruntime.StatusFailed || len(failedTask.Attempts) != 1 || failedTask.Attempts[0].CompletedAt == nil {
		t.Fatalf("terminal failure did not complete the worker attempt: %+v, %v", failedTask, err)
	}
	retried := captureWorkflowJSON[response](t, captureWorkflowRequest(t, mux, "POST", retryPath, "", nil, nil), http.StatusAccepted)
	queued, err := runtime.Get(t.Context(), "tenant", task.ID)
	if err != nil || retried.Run.RuntimeTaskID != task.ID || retried.Run.ProcessingStatus != "processing" || retried.Run.ErrorCode != "" || queued.Status != workerruntime.StatusQueued {
		t.Fatalf("manual retry did not clear run failure and requeue the same task: run=%+v task=%+v error=%v", retried.Run, queued, err)
	}
	claimed, err := runtime.Claim(t.Context(), "tenant", workerruntime.ClaimInput{
		QueueName: "page-processing", WorkerService: "page-processing-worker", WorkerInstanceID: "retry-worker", Limit: 1, LeaseSeconds: 300,
	})
	if err != nil || len(claimed) != 1 || claimed[0].ID != task.ID || claimed[0].LeaseToken == task.LeaseToken {
		t.Fatalf("retry did not get a fresh lease: %+v %v", claimed, err)
	}
	// 手动重试会复用任务 ID。旧 worker 仍能找到该任务，但不能写入新的配准尝试。
	requireCaptureWorkflowError(t, captureWorkflowRequest(t, mux, "POST", failPath, captureWorkflowBody(t, failure), nil, nil), http.StatusConflict, "capture_worker_lease_invalid")
	current, err := runtime.Get(t.Context(), "tenant", task.ID)
	run, runErr := store.GetRegistrationRun(t.Context(), "tenant", "run")
	if err != nil || runErr != nil || current.Revision != claimed[0].Revision || current.LeaseToken != claimed[0].LeaseToken ||
		run.ProcessingStatus != "processing" || run.ErrorCode != "" || len(audit.events) != 2 ||
		audit.events[0].Action != "page.registration_failed" || audit.events[1].Action != "page.registration_retried" {
		t.Fatalf("stale failure changed the active attempt or audit: task=%+v run=%+v audit=%+v errors=%v %v", current, run, audit.events, err, runErr)
	}
}

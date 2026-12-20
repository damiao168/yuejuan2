package capture

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestTemplateMatchMemoryReceiptRetainsFirstResponseAndAudit(t *testing.T) {
	store, runtime := NewMemoryStore(), workerruntime.NewMemoryStore()
	task := remediationMemoryRuntimeTask(t, runtime, "page_template_match_run", "run")
	store.templateMatches["run"] = TemplateMatchRun{ID: "run", RuntimeTaskID: task.ID, ProcessingStatus: "retryable_error", ErrorCode: "prior_failure"}
	audit := &collectionAuditRecorder{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /matches/{runId}/result", NewHandler(store, nil, nil, runtime, audit).CompleteTemplateMatch)
	request := func(input TemplateMatchResultInput) *httptest.ResponseRecorder {
		t.Helper()
		return captureWorkflowRequest(t, mux, "POST", "/matches/run/result", captureWorkflowBody(t, input), nil, nil)
	}
	input := TemplateMatchResultInput{
		TaskID: task.ID, LeaseToken: task.LeaseToken, ResultVersion: "fixture-v1", DurationMS: 17,
		Decision: "matched", SelectedTemplateID: "template", SelectedTemplateContentHash: "frozen-hash", Score: .94, Margin: .2,
		Candidates: []map[string]any{{"template_id": "template", "template_page_index": 2, "score": .94}},
	}
	invalid := input
	invalid.LeaseToken = "stale-lease"
	requireCaptureWorkflowError(t, request(invalid), http.StatusConflict, "capture_worker_lease_invalid")
	invalid = input
	invalid.Margin = 1.1
	requireCaptureWorkflowError(t, request(invalid), http.StatusBadRequest, "capture_invalid_input")
	invalid = input
	invalid.DurationMS = -1
	requireCaptureWorkflowError(t, request(invalid), http.StatusConflict, "capture_worker_result_rejected")
	current, err := store.GetTemplateMatchRun(t.Context(), "tenant", "run")
	leased, runtimeErr := runtime.Get(t.Context(), "tenant", task.ID)
	if err != nil || runtimeErr != nil || current.ProcessingStatus != "retryable_error" || current.ErrorCode != "prior_failure" ||
		leased.Status != workerruntime.StatusLeased || leased.Revision != task.Revision || len(audit.events) != 0 {
		t.Fatalf("invalid callback changed the match, lease or audit: run=%+v task=%+v audit=%+v errors=%v %v", current, leased, audit.events, err, runtimeErr)
	}
	response := request(input)
	firstBody := response.Body.String()
	accepted := captureWorkflowJSON[templateMatchResultResponse](t, response, http.StatusOK)
	if accepted.Run.ProcessingStatus != "completed" || accepted.Run.SelectedTemplateID != "template" || accepted.Run.ErrorCode != "" ||
		len(accepted.Run.Candidates) != 1 || accepted.Run.Candidates[0]["template_page_index"] != float64(2) ||
		accepted.RegistrationRuns == nil || len(accepted.RegistrationRuns) != 0 {
		t.Fatalf("accepted match lost selected template or candidate: %+v", accepted)
	}
	receipt, err := runtime.Get(t.Context(), "tenant", task.ID)
	if err != nil || receipt.Status != workerruntime.StatusSucceeded || receipt.ResultSchemaVersion != templateMatchResultReceiptVersion || receipt.ResultPayloadHash == "" {
		t.Fatalf("accepted match did not retain a worker receipt: %+v %v", receipt, err)
	}

	// 重发可携带新的耗时。候选证据属于已接受的结果，改写候选页码必须拒绝。
	input.DurationMS++
	replay := request(input)
	if replay.Code != http.StatusOK || replay.Body.String() != firstBody {
		t.Fatalf("same match did not replay its response: %d %s", replay.Code, replay.Body.String())
	}
	input.Candidates = []map[string]any{{"template_id": "template", "template_page_index": 3, "score": .94}}
	requireCaptureWorkflowError(t, request(input), http.StatusConflict, "capture_worker_result_conflict")
	saved, err := runtime.Get(t.Context(), "tenant", task.ID)
	if err != nil || saved.Revision != receipt.Revision || saved.DurationMS != receipt.DurationMS || saved.ResultPayloadHash != receipt.ResultPayloadHash ||
		len(audit.events) != 1 || audit.events[0].Action != "page.template_matched" || audit.events[0].TargetID != "run" {
		t.Fatalf("replay changed accepted receipt or audit: task=%+v audit=%+v err=%v", saved, audit.events, err)
	}
}

func TestTemplateMatchMemoryFailureUsesRuntimeRetryStatus(t *testing.T) {
	for _, tc := range []struct {
		name, taskStatus, runStatus string
		maxAttempts                 int
	}{
		{name: "retry available", taskStatus: workerruntime.StatusQueued, runStatus: "retryable_error", maxAttempts: 2},
		{name: "retry budget exhausted", taskStatus: workerruntime.StatusDeadLetter, runStatus: "terminal_error", maxAttempts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, runtime := NewMemoryStore(), workerruntime.NewMemoryStore()
			created, err := runtime.CreateTask(t.Context(), "tenant", "operator", workerruntime.CreateTaskInput{
				TaskType: "preprocess", QueueName: "page-processing", SourceType: "page_template_match_run", SourceID: "run",
				PayloadSchemaVersion: "fixture-v1", IdempotencyKey: "match-run", MaxAttempts: tc.maxAttempts,
			})
			if err != nil {
				t.Fatal(err)
			}
			claimed, err := runtime.Claim(t.Context(), "tenant", workerruntime.ClaimInput{
				QueueName: "page-processing", WorkerService: "page-processing-worker", WorkerInstanceID: "synthetic", Limit: 1, LeaseSeconds: 300,
			})
			if err != nil || len(claimed) != 1 || claimed[0].ID != created.ID {
				t.Fatalf("claim: %+v %v", claimed, err)
			}
			task := claimed[0]
			store.templateMatches["run"] = TemplateMatchRun{ID: "run", RuntimeTaskID: task.ID, ProcessingStatus: "processing"}
			audit := &collectionAuditRecorder{}
			mux := http.NewServeMux()
			mux.HandleFunc("POST /matches/{runId}/fail", NewHandler(store, nil, nil, runtime, audit).FailTemplateMatch)
			failure := TemplateMatchFailureInput{TaskID: task.ID, LeaseToken: "stale-lease", Retryable: true, ErrorCode: "template_unreadable"}
			const path = "/matches/run/fail"
			requireCaptureWorkflowError(t, captureWorkflowRequest(t, mux, "POST", path, captureWorkflowBody(t, failure), nil, nil), http.StatusConflict, "capture_worker_lease_invalid")
			current, err := store.GetTemplateMatchRun(t.Context(), "tenant", "run")
			if err != nil || current.ProcessingStatus != "processing" || len(audit.events) != 0 {
				t.Fatalf("invalid lease projected failure or audit: run=%+v audit=%+v err=%v", current, audit.events, err)
			}

			// worker 上报可重试只是请求。重试次数用尽时，匹配状态也必须转为终止。
			failure.LeaseToken = task.LeaseToken
			type response struct {
				Run        TemplateMatchRun
				TaskStatus string `json:"task_status"`
			}
			out := captureWorkflowJSON[response](t, captureWorkflowRequest(t, mux, "POST", path, captureWorkflowBody(t, failure), nil, nil), http.StatusOK)
			updated, err := runtime.Get(t.Context(), "tenant", task.ID)
			if err != nil || updated.Status != tc.taskStatus || out.TaskStatus != tc.taskStatus || out.Run.ProcessingStatus != tc.runStatus || out.Run.ErrorCode != failure.ErrorCode ||
				len(audit.events) != 1 || audit.events[0].Action != "page.template_match_failed" || audit.events[0].TargetID != "run" {
				t.Fatalf("failure did not reflect worker retry status: response=%+v task=%+v audit=%+v error=%v", out, updated, audit.events, err)
			}
		})
	}
}

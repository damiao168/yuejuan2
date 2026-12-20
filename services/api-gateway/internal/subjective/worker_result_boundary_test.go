package subjective

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/grading"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestWorkerResultHTTPRejectsInvalidScoringEvidenceAndClosesTask(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*AdapterOutput)
	}{
		{"total above question maximum", func(output *AdapterOutput) { output.SuggestedScore = 5.01 }},
		{"point above frozen rubric weight", func(output *AdapterOutput) { output.MatchedPoints[0].Score = 5.01 }},
		{"confidence above one", func(output *AdapterOutput) { output.Confidence = 1.01 }},
		{"total diverges from rubric points", func(output *AdapterOutput) { output.SuggestedScore-- }},
		{"evidence not in answer", func(output *AdapterOutput) { output.Evidence[0].AnswerText = "invented quotation" }},
		{"evidence bound to a different point", func(output *AdapterOutput) { output.Evidence[0].RubricPointID = "other-point" }},
		{"orphan evidence", func(output *AdapterOutput) {
			extra := output.Evidence[0]
			extra.EvidenceID = "orphan-evidence"
			output.Evidence = append(output.Evidence, extra)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newWorkerServiceFixture(t, CreateRunInput{}, "")
			input := workerBoundaryResult(fixture)
			tc.change(&input.Output)
			response := callWorkerBoundaryResult(t, fixture, input)
			if response.Code != http.StatusBadRequest || response.Header().Get(httpx.ErrorCodeHeader) != "invalid_model_output" {
				t.Fatalf("invalid suggestion passed settlement: %d %s", response.Code, response.Body)
			}
			var payload struct {
				TaskFailureRecorded bool `json:"task_failure_recorded"`
				Retryable           bool `json:"retryable"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			if !payload.TaskFailureRecorded || payload.Retryable {
				t.Fatalf("worker was not told to stop retrying a recorded rejection: %s", response.Body)
			}
			assertWorkerAndRunFailure(t, fixture, "invalid_model_output", RunFailed)
			if _, err := fixture.store.GetGradeByAdapterRequestID(t.Context(), workerServiceTenant, fixture.run.RequestID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("invalid worker output produced a grade: %v", err)
			}
		})
	}
}

func TestWorkerResultHTTPReplaysOnlyOriginalSubmittedEvidence(t *testing.T) {
	fixture := newWorkerServiceFixture(t, CreateRunInput{}, "")
	input := workerBoundaryResult(fixture)
	var savedGradeID, savedResultHash string
	for range 2 {
		response := callWorkerBoundaryResult(t, fixture, input)
		if response.Code != http.StatusOK {
			t.Fatalf("valid result failed: %d %s", response.Code, response.Body)
		}
		var completed WorkerCompletionResult
		if err := json.Unmarshal(response.Body.Bytes(), &completed); err != nil {
			t.Fatal(err)
		}
		if completed.Run.Status != RunSucceeded || completed.Task.Status != workerruntime.StatusSucceeded ||
			completed.Grade.ID == "" || completed.Run.GradeID != completed.Grade.ID ||
			completed.Grade.SuggestedScore != 5 || !completed.Grade.NeedsHumanReview {
			t.Fatalf("worker result not bound to one reviewable grade: %+v", completed)
		}
		task, err := fixture.runtime.Get(t.Context(), workerServiceTenant, fixture.task.ID)
		if err != nil || task.ResultPayloadHash == "" {
			t.Fatalf("completed task missing stored result hash: %v", err)
		}
		if savedGradeID != "" && (savedGradeID != completed.Grade.ID || savedResultHash != task.ResultPayloadHash) {
			t.Fatalf("exact replay replaced a saved result: first=%s next=%s", savedGradeID, completed.Grade.ID)
		}
		savedGradeID, savedResultHash = completed.Grade.ID, task.ResultPayloadHash
	}

	// 同分但引文不同，仍是另一份回执。已经成功的任务不能改写证据，也不能用旧回调重开租约。
	input.Output.Evidence[0].AnswerText = "answer"
	response := callWorkerBoundaryResult(t, fixture, input)
	if response.Code != http.StatusConflict || response.Header().Get(httpx.ErrorCodeHeader) != "subjective_task_completion_rejected" {
		t.Fatalf("updated evidence changed an accepted completion: %d %s", response.Code, response.Body)
	}
	grade, gradeErr := fixture.store.GetGradeByAdapterRequestID(t.Context(), workerServiceTenant, fixture.run.RequestID)
	task, taskErr := fixture.runtime.Get(t.Context(), workerServiceTenant, fixture.task.ID)
	if gradeErr != nil || taskErr != nil || grade.ID != savedGradeID || len(grade.Evidence) != 1 ||
		grade.Evidence[0].AnswerText != "synthetic answer" || task.Status != workerruntime.StatusSucceeded ||
		task.ResultPayloadHash != savedResultHash {
		t.Fatalf("conflicting replay mutated grade or task: grade=%s task=%s errors=%v/%v", grade.ID, task.Status, gradeErr, taskErr)
	}
}

func TestWorkerResultHTTPConcurrentPlatformReplay(t *testing.T) {
	fixture := newWorkerServiceFixture(t, CreateRunInput{}, "")
	audit := auth.NewMemoryStore()
	handler := func() http.Handler {
		h := NewHandler(fixture.store, NewMockLLMAdapter(), audit).WithWorkerRuntimeStore(fixture.runtime)
		return auth.RequireServiceUser(workerruntime.TaskCompletionScope(fixture.runtime)(
			workerruntime.RequireTaskSource("subjective_grading_run", "runId")(http.HandlerFunc(h.CompleteWorker))))
	}
	worker := auth.User{ID: "platform-worker", TenantID: auth.PlatformTenantID, Roles: []string{auth.RoleSubjectiveGradingWorker}}
	post := func(t *testing.T, h http.Handler, user auth.User, input WorkerResultInput, source, instance, idem string, want int) string {
		t.Helper()
		request := subjectiveTestRequest(t, http.MethodPost, user, input, map[string]string{"runId": source})
		request.Header.Set(workerruntime.TaskIDHeader, fixture.task.ID)
		request.Header.Set(workerruntime.TaskLeaseHeader, fixture.task.LeaseToken)
		request.Header.Set(workerruntime.WorkerServiceHeader, fixture.task.WorkerService)
		request.Header.Set(workerruntime.WorkerInstanceIDHeader, instance)
		request.Header.Set("Idempotency-Key", idem)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, request)
		if rec.Code != want {
			t.Fatalf("status=%d want=%d: %s", rec.Code, want, rec.Body.String())
		}
		return rec.Body.String()
	}
	input := workerBoundaryResult(fixture)
	var responses [2]string
	h := handler()
	t.Run("concurrent", func(t *testing.T) {
		for i, name := range []string{"first", "second"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				responses[i] = post(t, h, worker, input, fixture.run.ID, fixture.task.WorkerInstanceID, name, http.StatusOK)
			})
		}
	})
	var accepted WorkerCompletionResult
	if responses[0] != responses[1] || json.Unmarshal([]byte(responses[0]), &accepted) != nil ||
		accepted.Grade.ID == "" || accepted.Task.Result[workerCompletionSnapshotKey] != nil {
		t.Fatalf("concurrent callbacks changed or exposed the response receipt: %q / %q", responses[0], responses[1])
	}
	// 用新的 handler 重发，确保重放依赖持久任务回执。后来补录的运行诊断不能填进原响应。
	drifted, err := fixture.store.UpdateRun(t.Context(), workerServiceTenant, fixture.run.ID, UpdateRunInput{
		Status: RunSucceeded, GradeID: accepted.Grade.ID, ExecutionDiagnostics: truncatedDiagnostics(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := post(t, handler(), worker, input, fixture.run.ID, fixture.task.WorkerInstanceID, "", http.StatusOK); got != responses[0] {
		t.Fatalf("replay changed the original response: %q", got)
	}
	current, err := fixture.store.GetRun(t.Context(), workerServiceTenant, fixture.run.ID)
	if err != nil || !current.UpdatedAt.Equal(drifted.UpdatedAt) || current.ExecutionDiagnostics == nil {
		t.Fatalf("replay changed the later run: %+v %v", current, err)
	}
	changed := input
	changed.Output.StudentFeedback = "changed result with the same key"
	post(t, h, worker, changed, fixture.run.ID, fixture.task.WorkerInstanceID, "first", http.StatusConflict)
	post(t, h, worker, input, "another-run", fixture.task.WorkerInstanceID, "first", http.StatusForbidden)
	post(t, h, worker, input, fixture.run.ID, "another-worker", "first", http.StatusForbidden)
	worker.TenantID = "another-school"
	post(t, h, worker, input, fixture.run.ID, fixture.task.WorkerInstanceID, "first", http.StatusForbidden)
	events := audit.Audits()
	if len(events) != 1 || events[0].TenantID != workerServiceTenant || events[0].ActorID != "" ||
		events[0].Action != "subjective.worker_completed" || events[0].TargetID != fixture.run.ID {
		t.Fatalf("worker result emitted incorrect audit facts: %+v", events)
	}
}

func workerBoundaryResult(fixture workerServiceFixture) WorkerResultInput {
	run := fixture.run
	return WorkerResultInput{
		TaskID: fixture.task.ID, LeaseToken: fixture.task.LeaseToken, ResultSchemaVersion: "subjective-grade-v1",
		Output: AdapterOutput{
			RequestID: run.RequestID, ModelVersion: run.ModelVersion, PromptVersion: run.PromptVersion, RubricVersion: run.RubricVersion,
			SuggestedScore: 5, Confidence: .9, NeedsHumanReview: true, DeliveryMode: "teacher_suggestion", CapabilityProfile: "synthetic",
			StudentFeedback: "pending teacher review", TeacherNote: "synthetic suggestion",
			MatchedPoints: []grading.PointResult{{Code: "p1", Score: 5, EvidenceIDs: []string{"e1"}}},
			Evidence:      []grading.Evidence{{EvidenceID: "e1", RubricPointID: "p1", AnswerText: "synthetic answer", Location: "answer_text", Confidence: .9}},
			Telemetry:     AdapterTelemetry{Adapter: "synthetic", Provider: "local", Deployment: "test", Region: "test", Attempts: 1},
			RawOutput:     map[string]any{"fixture": true},
		},
	}
}

func callWorkerBoundaryResult(t *testing.T, fixture workerServiceFixture, input WorkerResultInput) *httptest.ResponseRecorder {
	t.Helper()
	handler := NewHandler(fixture.store, NewMockLLMAdapter(), nil).WithWorkerRuntimeStore(fixture.runtime)
	request := subjectiveTestRequest(t, http.MethodPost, auth.User{ID: "worker-1", TenantID: workerServiceTenant}, input,
		map[string]string{"runId": fixture.run.ID})
	response := httptest.NewRecorder()
	handler.CompleteWorker(response, request)
	return response
}

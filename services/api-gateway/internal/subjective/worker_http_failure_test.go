package subjective

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func subjectiveTestRequest(t *testing.T, method string, user auth.User, body any, path map[string]string) *http.Request {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	request := httptest.NewRequest(method, "/", bytes.NewReader(raw))
	for name, value := range path {
		request.SetPathValue(name, value)
	}
	return request.WithContext(auth.WithUser(request.Context(), user))
}

type failingSubjectiveAdapter struct {
	err   error
	calls int
}

func (*failingSubjectiveAdapter) Name() string { return "synthetic_failure" }

func (a *failingSubjectiveAdapter) Grade(context.Context, AdapterInput) (AdapterOutput, error) {
	a.calls++
	return AdapterOutput{}, a.err
}

func TestFailWorkerHTTPPreservesTaskAndRunOnRejectedCallback(t *testing.T) {
	t.Run("unavailable runtime", func(t *testing.T) {
		response := httptest.NewRecorder()
		request := subjectiveTestRequest(t, http.MethodPost, auth.User{}, nil, nil)
		NewHandler(NewMemoryStore(), NewMockLLMAdapter(), nil).FailWorker(response, request)
		if response.Code != http.StatusServiceUnavailable || response.Header().Get(httpx.ErrorCodeHeader) != "subjective_worker_unavailable" {
			t.Fatalf("unexpected missing-runtime response: %d %s", response.Code, response.Body)
		}
	})

	for _, tc := range []struct {
		name     string
		reject   func(*WorkerFailureInput)
		rejected string
	}{
		{"different task", func(input *WorkerFailureInput) { input.TaskID = "another-task" }, "subjective_task_mismatch"},
		{"stale lease", func(input *WorkerFailureInput) { input.LeaseToken = "previous-lease" }, "subjective_task_failure_rejected"},
		{"current lease", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newWorkerServiceFixture(t, CreateRunInput{}, "")
			handler := NewHandler(fixture.store, NewMockLLMAdapter(), nil).WithWorkerRuntimeStore(fixture.runtime)
			input := WorkerFailureInput{TaskID: fixture.task.ID, LeaseToken: fixture.task.LeaseToken, ErrorCode: "provider_timeout", Retryable: true}
			if tc.reject != nil {
				tc.reject(&input)
			}
			request := subjectiveTestRequest(t, http.MethodPost, auth.User{ID: "worker-1", TenantID: workerServiceTenant}, input, map[string]string{"runId": fixture.run.ID})
			response := httptest.NewRecorder()
			handler.FailWorker(response, request)
			task, taskErr := fixture.runtime.Get(t.Context(), workerServiceTenant, fixture.task.ID)
			run, runErr := fixture.store.GetRun(t.Context(), workerServiceTenant, fixture.run.ID)
			if taskErr != nil || runErr != nil {
				t.Fatalf("read task and run: %v, %v", taskErr, runErr)
			}
			if tc.rejected != "" {
				if response.Code != http.StatusConflict || response.Header().Get(httpx.ErrorCodeHeader) != tc.rejected {
					t.Fatalf("unexpected conflict response: %d %s", response.Code, response.Body)
				}
				if task.Status != fixture.task.Status || task.LeaseToken != fixture.task.LeaseToken || run.Status != fixture.run.Status || run.ErrorCode != fixture.run.ErrorCode {
					t.Fatal("rejected callback changed the active attempt or its run")
				}
				return
			}
			if response.Code != http.StatusOK || task.Status != workerruntime.StatusQueued || task.NotBefore == nil || run.Status != RunQueued ||
				task.ErrorCode != input.ErrorCode || run.ErrorCode != input.ErrorCode || run.AttemptCount != task.AttemptCount {
				t.Fatalf("accepted retryable failure did not requeue task and run together: %d %s", response.Code, response.Body)
			}
		})
	}
}

func TestSubjectiveCallbacksHTTPRejectExpiredLease(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler func(*Handler, http.ResponseWriter, *http.Request)
		input   func(workerServiceFixture) any
		code    string
	}{
		{
			name: "result", handler: (*Handler).CompleteWorker, code: "subjective_task_lease_mismatch",
			input: func(f workerServiceFixture) any { return workerBoundaryResult(f) },
		},
		{
			name: "failure", handler: (*Handler).FailWorker, code: "subjective_task_failure_rejected",
			input: func(f workerServiceFixture) any {
				return WorkerFailureInput{TaskID: f.task.ID, LeaseToken: f.task.LeaseToken, ErrorCode: "provider_timeout", Retryable: true}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newWorkerServiceFixture(t, CreateRunInput{}, "")
			// 已过期但尚未被重新领取的旧租约也必须失效。直接设置到期时间避免等待。
			fixture.runtime.ForceExpireLeaseForTest(fixture.task.ID)
			audits := auth.NewMemoryStore()
			handler := NewHandler(fixture.store, NewMockLLMAdapter(), audits).WithWorkerRuntimeStore(fixture.runtime)
			request := subjectiveTestRequest(t, http.MethodPost, auth.User{ID: "worker-1", TenantID: workerServiceTenant},
				tc.input(fixture), map[string]string{"runId": fixture.run.ID})
			response := httptest.NewRecorder()
			tc.handler(handler, response, request)
			if response.Code != http.StatusConflict || response.Header().Get(httpx.ErrorCodeHeader) != tc.code {
				t.Fatalf("expired callback must fail before settlement: %d %s", response.Code, response.Body)
			}
			task, taskErr := fixture.runtime.Get(t.Context(), workerServiceTenant, fixture.task.ID)
			run, runErr := fixture.store.GetRun(t.Context(), workerServiceTenant, fixture.run.ID)
			if taskErr != nil || runErr != nil || task.Status != fixture.task.Status || task.LeaseToken != fixture.task.LeaseToken ||
				task.ResultPayloadHash != "" || run.Status != fixture.run.Status || run.GradeID != "" || len(audits.Audits()) != 0 {
				t.Fatalf("expired callback changed the attempt or audit: task=%s run=%s errors=%v/%v", task.Status, run.Status, taskErr, runErr)
			}
			if _, err := fixture.store.GetGradeByAdapterRequestID(t.Context(), workerServiceTenant, fixture.run.RequestID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("expired callback left a grade: %v", err)
			}
		})
	}
}

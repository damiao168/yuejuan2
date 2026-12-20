package subjective

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/aieligibility"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type queueTestAdapter struct {
	*MockLLMAdapter
	grade func(context.Context, AdapterInput) (AdapterOutput, error)
}

func (a queueTestAdapter) Grade(ctx context.Context, input AdapterInput) (AdapterOutput, error) {
	return a.grade(ctx, input)
}

type queueTestRuntime struct {
	workerruntime.Store
	heartbeat func(context.Context, string, string, workerruntime.HeartbeatInput) (workerruntime.Task, error)
}

func (r queueTestRuntime) Heartbeat(ctx context.Context, tenantID, taskID string, input workerruntime.HeartbeatInput) (workerruntime.Task, error) {
	return r.heartbeat(ctx, tenantID, taskID, input)
}

func addQueueTestRun(t *testing.T, store *MemoryStore, runtime *workerruntime.MemoryStore, tenantID string, priority int) (GradingRun, workerruntime.Task) {
	t.Helper()
	value := serviceTestContext()
	value.SegmentID += "-" + tenantID
	store.AddContext(tenantID, value.SegmentID, value)
	input := serviceTestRunInput(value)
	input.RequestID += "-" + tenantID
	batch, err := store.CreateBatch(t.Context(), tenantID, "teacher-1", CreateBatchInput{IdempotencyKey: "batch-" + input.RequestID, SegmentIDs: []string{value.SegmentID}})
	if err != nil {
		t.Fatal(err)
	}
	input.BatchID = batch.ID
	run, err := store.GetOrCreateRun(t.Context(), tenantID, "teacher-1", input)
	if err != nil {
		t.Fatal(err)
	}
	task, err := runtime.CreateTask(t.Context(), tenantID, "teacher-1", workerruntime.CreateTaskInput{
		TaskType: "ai_grade", QueueName: subjectiveQueueName, SourceType: "subjective_grading_run", SourceID: run.ID,
		Payload: map[string]any{"run_id": run.ID}, PayloadSchemaVersion: "subjective-grade-v1",
		IdempotencyKey: "task-" + run.RequestID, Priority: priority, MaxAttempts: 2, RetryBackoffSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	return run, task
}

func newQueueTestWorker(t *testing.T, store *MemoryStore, runtime *workerruntime.MemoryStore, adapter LLMGradingAdapter) *WorkerQueue {
	t.Helper()
	worker, err := NewHandler(store, adapter, nil).WithWorkerRuntimeStore(runtime).NewWorkerQueue(15 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

func readQueueTestState(t *testing.T, store *MemoryStore, runtime *workerruntime.MemoryStore, run GradingRun, task workerruntime.Task) (GradingRun, workerruntime.Task) {
	t.Helper()
	run, runErr := store.GetRun(t.Context(), run.TenantID, run.ID)
	task, taskErr := runtime.Get(t.Context(), task.TenantID, task.ID)
	if runErr != nil || taskErr != nil {
		t.Fatalf("read source run and task: %v, %v", runErr, taskErr)
	}
	return run, task
}

func TestWorkerQueueProcessesOneTaskInLeasedTenant(t *testing.T) {
	store, runtime := NewMemoryStore(), workerruntime.NewMemoryStore()
	firstRun, firstTask := addQueueTestRun(t, store, runtime, "school-a", 1)
	secondRun, secondTask := addQueueTestRun(t, store, runtime, "school-b", 2)
	var contexts []workerruntime.Task
	mock := NewMockLLMAdapter()
	adapter := queueTestAdapter{MockLLMAdapter: mock, grade: func(ctx context.Context, input AdapterInput) (AdapterOutput, error) {
		capability, ok := workerruntime.TaskCapabilityFromContext(ctx)
		tenant, scoped := db.TenantFromContext(ctx)
		if !ok || !scoped || tenant != capability.TenantID || capability.LeaseToken == "" {
			t.Errorf("model lacked current task and tenant scope: tenant=%q task=%q", tenant, capability.ID)
		}
		contexts = append(contexts, capability)
		return mock.Grade(ctx, input)
	}}
	worker := newQueueTestWorker(t, store, runtime, adapter)
	if claimed, err := worker.RunOnce(t.Context()); err != nil || !claimed {
		t.Fatalf("first poll: claimed=%t err=%v", claimed, err)
	}
	firstRun, firstTask = readQueueTestState(t, store, runtime, firstRun, firstTask)
	secondRun, secondTask = readQueueTestState(t, store, runtime, secondRun, secondTask)
	if firstRun.Status != RunSucceeded || firstRun.GradeID == "" || firstTask.Status != workerruntime.StatusSucceeded ||
		secondRun.Status != RunQueued || secondTask.Status != workerruntime.StatusQueued || secondTask.AttemptCount != 0 {
		t.Fatalf("first poll settled wrong tasks: statuses=%s/%s, %s/%s", firstRun.Status, firstTask.Status, secondRun.Status, secondTask.Status)
	}
	if claimed, err := worker.RunOnce(t.Context()); err != nil || !claimed {
		t.Fatalf("second poll: claimed=%t err=%v", claimed, err)
	}
	secondRun, secondTask = readQueueTestState(t, store, runtime, secondRun, secondTask)
	if secondRun.Status != RunSucceeded || secondRun.GradeID == "" || secondRun.GradeID == firstRun.GradeID || secondTask.Status != workerruntime.StatusSucceeded ||
		len(contexts) != 2 || contexts[0].ID != firstTask.ID || contexts[1].ID != secondTask.ID {
		t.Fatalf("second poll failed to settle the remaining tenant's task: status=%s/%s, calls=%d", secondRun.Status, secondTask.Status, len(contexts))
	}
	for _, capability := range contexts {
		if capability.WorkerService != subjectiveQueueService || !strings.HasPrefix(capability.WorkerInstanceID, "go-subjective-") {
			t.Fatalf("unexpected claim owner: %s/%s", capability.WorkerService, capability.WorkerInstanceID)
		}
	}
	if claimed, err := worker.RunOnce(t.Context()); err != nil || claimed {
		t.Fatalf("empty poll: claimed=%t err=%v", claimed, err)
	}
}

func TestWorkerQueueProviderFailureOnlyRetriesSafeRequests(t *testing.T) {
	for _, tc := range []struct {
		name, taskStatus, runStatus, code string
		err                               *GradingAgentError
	}{
		{"temporary outage", workerruntime.StatusQueued, RunQueued, "ai_service_unavailable", &GradingAgentError{Code: "provider_unavailable", Retryable: true}},
		{"unconfigured", workerruntime.StatusFailed, RunFailed, "ai_service_not_configured", &GradingAgentError{Code: "adapter_not_configured"}},
		{"incomplete response", workerruntime.StatusFailed, RunFailed, "ai_output_incomplete", &GradingAgentError{Code: "synthetic-private-provider-code", Retryable: true, ExecutionDiagnostics: truncatedDiagnostics()}},
		{"provider timeout", workerruntime.StatusFailed, RunFailed, "ai_service_unavailable", &GradingAgentError{Code: "model_timeout", Retryable: true, cause: context.DeadlineExceeded}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, runtime := NewMemoryStore(), workerruntime.NewMemoryStore()
			run, task := addQueueTestRun(t, store, runtime, "school-a", 1)
			adapter := &failingSubjectiveAdapter{err: tc.err}
			worker := newQueueTestWorker(t, store, runtime, adapter)
			if claimed, err := worker.RunOnce(t.Context()); err != nil || !claimed {
				t.Fatalf("poll: claimed=%t err=%v", claimed, err)
			}
			run, task = readQueueTestState(t, store, runtime, run, task)
			if task.Status != tc.taskStatus || run.Status != tc.runStatus || run.ErrorCode != tc.code || task.ErrorCode != tc.code ||
				run.GradeID != "" || task.AttemptCount != 1 || run.AttemptCount != task.AttemptCount || adapter.calls != 1 ||
				(task.NotBefore != nil) != (tc.taskStatus == workerruntime.StatusQueued) {
				t.Fatalf("failed task/run diverged: task=%s/%s attempt %d, run=%s/%s attempt %d, calls=%d", task.Status, task.ErrorCode, task.AttemptCount, run.Status, run.ErrorCode, run.AttemptCount, adapter.calls)
			}
			if (run.ExecutionDiagnostics != nil) != (tc.err.ExecutionDiagnostics != nil) {
				t.Fatalf("execution diagnostics not preserved: %#v", run.ExecutionDiagnostics)
			}
			if tc.code == "ai_output_incomplete" {
				detail, err := json.Marshal(task.ErrorDetail)
				if err != nil || run.ExecutionDiagnostics.FailureKind != "output_truncated" || strings.Contains(string(detail), tc.err.Code) {
					t.Fatalf("truncated provider response lost safe diagnostics or stored the private code: %s, %v", detail, err)
				}
			}
		})
	}
}

func TestWorkerQueueStopsInFlightHeartbeatBeforeSettling(t *testing.T) {
	store, runtime := NewMemoryStore(), workerruntime.NewMemoryStore()
	run, task := addQueueTestRun(t, store, runtime, "school-a", 1)
	started, stopped := make(chan struct{}), make(chan struct{})
	mock := NewMockLLMAdapter()
	worker := newQueueTestWorker(t, store, runtime, queueTestAdapter{MockLLMAdapter: mock, grade: func(ctx context.Context, input AdapterInput) (AdapterOutput, error) {
		select {
		case <-started:
			return mock.Grade(ctx, input)
		case <-ctx.Done():
			return AdapterOutput{}, ctx.Err()
		}
	}})
	worker.heartbeatInterval = time.Millisecond
	worker.runtime = queueTestRuntime{Store: runtime, heartbeat: func(ctx context.Context, tenantID, taskID string, input workerruntime.HeartbeatInput) (workerruntime.Task, error) {
		close(started)
		defer close(stopped)
		boundTenant, _ := db.TenantFromContext(ctx)
		capability, _ := workerruntime.TaskCapabilityFromContext(ctx)
		if tenantID != task.TenantID || boundTenant != tenantID || taskID != task.ID || input.WorkerInstanceID != worker.instanceID ||
			input.LeaseToken == "" || capability.LeaseToken != input.LeaseToken || input.LeaseSeconds != subjectiveQueueLeaseSeconds {
			t.Errorf("heartbeat used a different lease or tenant")
		}
		<-ctx.Done()
		return workerruntime.Task{}, ctx.Err()
	}}
	worker.result.pipeline.recordCalibration = func(context.Context, string, string, Context, ModelPolicy, aieligibility.Decision, *AdapterOutput) error {
		select {
		case <-stopped:
			return nil
		default:
			return errors.New("settlement began while a renewal was still active")
		}
	}
	if claimed, err := worker.RunOnce(t.Context()); err != nil || !claimed {
		t.Fatalf("poll: claimed=%t err=%v", claimed, err)
	}
	run, task = readQueueTestState(t, store, runtime, run, task)
	if run.Status != RunSucceeded || task.Status != workerruntime.StatusSucceeded {
		t.Fatalf("planned heartbeat cancellation prevented settlement: %s/%s", run.Status, task.Status)
	}
}

func TestWorkerQueueDiscardsOutputAfterLeaseRejection(t *testing.T) {
	store, runtime := NewMemoryStore(), workerruntime.NewMemoryStore()
	run, task := addQueueTestRun(t, store, runtime, "school-a", 1)
	started := make(chan struct{})
	mock := NewMockLLMAdapter()
	worker := newQueueTestWorker(t, store, runtime, queueTestAdapter{MockLLMAdapter: mock, grade: func(ctx context.Context, input AdapterInput) (AdapterOutput, error) {
		close(started)
		<-ctx.Done()
		// 模拟供应商在取消后仍返回成功。队列必须丢弃这次迟到的建议。
		return mock.Grade(ctx, input)
	}})
	worker.heartbeatInterval = time.Millisecond
	worker.runtime = queueTestRuntime{Store: runtime, heartbeat: func(ctx context.Context, tenantID, taskID string, _ workerruntime.HeartbeatInput) (workerruntime.Task, error) {
		select {
		case <-started:
		case <-ctx.Done():
			return workerruntime.Task{}, ctx.Err()
		}
		if _, err := runtime.Cancel(ctx, tenantID, taskID); err != nil {
			return workerruntime.Task{}, err
		}
		return workerruntime.Task{}, workerruntime.ErrLeaseMismatch
	}}
	if claimed, err := worker.RunOnce(t.Context()); !errors.Is(err, workerruntime.ErrLeaseMismatch) || !claimed {
		t.Fatalf("poll should observe lost lease: claimed=%t err=%v", claimed, err)
	}
	run, task = readQueueTestState(t, store, runtime, run, task)
	if task.Status != workerruntime.StatusCancelled || run.Status != RunProcessing || run.GradeID != "" || run.ErrorCode != "" {
		t.Fatalf("stale result modified persisted state: %s/%s", run.Status, task.Status)
	}
	if _, err := store.GetGradeByAdapterRequestID(t.Context(), run.TenantID, run.RequestID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale result created a grade: %v", err)
	}
}

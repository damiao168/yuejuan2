package paper

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/safego"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestParseFinalizationContextSurvivesExecutionCancellation(t *testing.T) {
	executionCtx, cancelExecution := context.WithCancel(context.Background())
	cancelExecution()
	finalizeCtx, cancelFinalize := finalizationContext(executionCtx)
	defer cancelFinalize()
	if err := finalizeCtx.Err(); err != nil {
		t.Fatalf("finalization inherited canceled execution context: %v", err)
	}
	deadline, ok := finalizeCtx.Deadline()
	if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > parseFinalizationTimeout {
		t.Fatalf("finalization context is not independently bounded: deadline=%v ok=%v", deadline, ok)
	}
}

func TestParseTaskExecutorLeaseAlwaysExceedsConfiguredTimeout(t *testing.T) {
	service := NewDocumentImportService(NewPostgresStore(nil), nil, nil, "", "", 0)
	runtime := workerruntime.NewMemoryStore()
	for _, timeout := range []time.Duration{0, 30 * time.Second, 58 * time.Minute} {
		executor, err := NewParseTaskExecutor(service, runtime, timeout)
		if err != nil {
			t.Fatalf("timeout %s rejected: %v", timeout, err)
		}
		if executor.executionTimeout < service.parserTimeout || executor.executionTimeout < timeout {
			t.Fatalf("executor timeout %s does not cover parser timeout %s and requested timeout %s", executor.executionTimeout, service.parserTimeout, timeout)
		}
		if time.Duration(executor.leaseSeconds)*time.Second < executor.executionTimeout+time.Minute {
			t.Fatalf("timeout %s has unsafe lease %s", timeout, time.Duration(executor.leaseSeconds)*time.Second)
		}
	}
}

func TestParseExecutionErrorCarriesCorrelationWithoutLeaseToken(t *testing.T) {
	task := workerruntime.Task{ID: "task-1", AttemptCount: 3, LeaseToken: "must-not-leak"}
	binding := PaperImportRunBinding{ImportID: "import-1", RunID: "run-2", Generation: 2}
	err := executionError(workerruntime.ErrLeaseMismatch, task, binding, "paper_import_lease_mismatch", "rejected")
	var detail *ParseExecutionError
	if !errors.As(err, &detail) || !errors.Is(err, workerruntime.ErrLeaseMismatch) {
		t.Fatalf("correlated error must preserve its cause: %v", err)
	}
	if detail.ImportID != "import-1" || detail.RunID != "run-2" || detail.Generation != 2 || detail.TaskID != "task-1" || detail.Attempt != 3 {
		t.Fatalf("missing correlation fields: %#v", detail)
	}
	if strings.Contains(err.Error(), task.LeaseToken) || detail.LeaseValidation != "rejected" {
		t.Fatalf("lease diagnostic must report only the validation conclusion: %#v", detail)
	}
}

func TestParseTaskExecutorRejectsTimeoutWithoutLeaseSafetyMargin(t *testing.T) {
	service := NewDocumentImportService(NewPostgresStore(nil), nil, nil, "", "", 0)
	_, err := NewParseTaskExecutor(service, workerruntime.NewMemoryStore(), 60*time.Minute)
	if err == nil || !strings.Contains(err.Error(), "safety margin") {
		t.Fatalf("unsafe timeout accepted: %v", err)
	}
}

func TestParseHeartbeatDoesNotAdvanceEventSequenceWithoutNewProgress(t *testing.T) {
	ctx := context.Background()
	runtime := workerruntime.NewMemoryStore()
	created, err := runtime.CreateTask(ctx, "tenant-1", "actor-1", workerruntime.CreateTaskInput{
		TaskType: "paper_parse", QueueName: "paper-parse", SourceType: "paper_import_parse", SourceID: "input-1",
		IdempotencyKey: "paper-parse:input-1", PayloadSchemaVersion: "paper-parse.v1", MaxAttempts: 1, RetryBackoffSeconds: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := runtime.Claim(ctx, "tenant-1", workerruntime.ClaimInput{
		QueueName: "paper-parse", WorkerService: "api-gateway-paper-parser", WorkerInstanceID: "parser-1", Limit: 1, LeaseSeconds: 300,
	})
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim parse task: %v %#v", err, claimed)
	}
	executionCtx, cancelExecution := context.WithCancel(ctx)
	heartbeat := newParseTaskHeartbeat(runtime, claimed[0], "parser-1", 300, 5*time.Millisecond, cancelExecution)
	if err := heartbeat.setProgress(executionCtx, "model_request", 0, 2, "compact_model", "正在处理"); err != nil {
		t.Fatal(err)
	}
	first, _ := runtime.Get(ctx, "tenant-1", created.ID)
	heartbeat.start(executionCtx)
	time.Sleep(18 * time.Millisecond)
	if err := heartbeat.close(); err != nil {
		t.Fatal(err)
	}
	last, _ := runtime.Get(ctx, "tenant-1", created.ID)
	cancelExecution()
	if last.Progress["event_seq"] != first.Progress["event_seq"] {
		t.Fatalf("liveness heartbeat changed factual event sequence: first=%#v last=%#v", first.Progress, last.Progress)
	}
	if !last.UpdatedAt.After(first.UpdatedAt) {
		t.Fatalf("periodic heartbeat did not update liveness timestamp: first=%v last=%v", first.UpdatedAt, last.UpdatedAt)
	}
}

func TestNormalizedParseProgressRejectsInventedOrFractionalCounts(t *testing.T) {
	phase, completed, total, route := normalizedParseProgress(map[string]any{
		"phase": "invented", "route": "invented", "completed": 1.5, "total": 2.0,
	})
	if phase != "structuring" || completed != 0 || total != 0 || route != "" {
		t.Fatalf("untrusted progress was accepted: %q %d/%d %q", phase, completed, total, route)
	}
}

type panicParseInputReader struct{}

func (panicParseInputReader) LoadPaperImportParseRunInput(context.Context, string, string) (PaperImportRunBinding, error) {
	panic("injected parse input failure")
}

type parsePanicCommitter struct {
	failure  PaperImportRuntimeFailure
	importID string
}

func (c *parsePanicCommitter) CompletePaperImportParseTask(context.Context, string, string, string, PaperImportRunBinding, PaperImportParseResult, int) (PaperImportJob, error) {
	return PaperImportJob{}, errors.New("unexpected success settlement")
}

func (c *parsePanicCommitter) FailPaperImportRuntime(_ context.Context, _, importID string, failure PaperImportRuntimeFailure) error {
	c.importID, c.failure = importID, failure
	return nil
}

func TestClaimedPaperParsePanicFinalizesFailure(t *testing.T) {
	ctx := t.Context()
	runtime := workerruntime.NewMemoryStore()
	_, err := runtime.CreateTask(ctx, "tenant-1", "actor-1", workerruntime.CreateTaskInput{
		TaskType: "paper_parse", QueueName: "paper-parse", SourceType: "paper_import_parse", SourceID: "input-1",
		IdempotencyKey: "paper-parse:input-1", PayloadSchemaVersion: "paper-parse.v1",
		Payload: map[string]any{"paper_import_id": "import-1"}, MaxAttempts: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	committer := &parsePanicCommitter{}
	var reported string
	executor := &ParseTaskExecutor{
		inputs: panicParseInputReader{}, committer: committer, runtime: runtime,
		instanceID: "parser-1", leaseSeconds: 300, heartbeatInterval: time.Minute,
		reportPanic: func(_ context.Context, worker, _ string) { reported = worker },
	}
	worked, err := executor.RunOnce(ctx)
	if !worked || !errors.Is(err, safego.ErrPanic) {
		t.Fatalf("parse panic did not return through the claimed failure path: worked=%v err=%v", worked, err)
	}
	if reported != "paper_parse" || committer.importID != "import-1" || committer.failure.Retryable ||
		committer.failure.LeaseToken == "" || committer.failure.ErrorCode != "paper_parse_failed" {
		t.Fatalf("panic failed to settle the original lease: report=%q import=%q error_code=%q", reported, committer.importID, committer.failure.ErrorCode)
	}
}

type heartbeatCancelledParseRepository struct{ PaperImportRepository }

func (heartbeatCancelledParseRepository) GetPaperImport(context.Context, string, string) (PaperImportJob, error) {
	return PaperImportJob{ID: "import-1", RunID: "run-1", Generation: 1, Status: "processing"}, nil
}

func (heartbeatCancelledParseRepository) LoadPaperImportParseRunInput(context.Context, string, string) (PaperImportRunBinding, error) {
	return PaperImportRunBinding{ImportID: "import-1", RunID: "run-1", Generation: 1}, nil
}

type heartbeatCancelledDocumentParser struct{}

func (heartbeatCancelledDocumentParser) Parse(ctx context.Context, _ DocumentParseRequest, _ func(map[string]any) error) (DocumentParseResponse, error) {
	<-ctx.Done()
	return DocumentParseResponse{}, ctx.Err()
}

type parseHeartbeatFailureRuntime struct {
	workerruntime.Store
	calls int
}

func (s *parseHeartbeatFailureRuntime) Heartbeat(ctx context.Context, tenantID, taskID string, input workerruntime.HeartbeatInput) (workerruntime.Task, error) {
	s.calls++
	if s.calls > 1 {
		panic("injected parse heartbeat failure")
	}
	return s.Store.Heartbeat(ctx, tenantID, taskID, input)
}

// 初始续租成功后，虚拟时钟触发后台续租 panic；解析器按常规返回取消错误，结算仍禁止自动重试。
func TestClaimedPaperParseHeartbeatPanicPreservesNonRetryableFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runtime := &parseHeartbeatFailureRuntime{Store: workerruntime.NewMemoryStore()}
		_, err := runtime.CreateTask(t.Context(), "tenant-1", "actor-1", workerruntime.CreateTaskInput{
			TaskType: "paper_parse", QueueName: "paper-parse", SourceType: "paper_import_parse", SourceID: "input-1",
			IdempotencyKey: "paper-parse:input-1", PayloadSchemaVersion: "paper-parse.v1",
			Payload: map[string]any{"paper_import_id": "import-1"}, MaxAttempts: 2,
		})
		if err != nil {
			t.Fatal(err)
		}
		repository := heartbeatCancelledParseRepository{}
		service := NewDocumentImportService(repository, nil, nil, "", "", time.Minute)
		service.parser = heartbeatCancelledDocumentParser{}
		committer := &parsePanicCommitter{}
		var reports int
		executor := &ParseTaskExecutor{
			service: service, inputs: repository, committer: committer, runtime: runtime,
			instanceID: "parser-1", leaseSeconds: 300, heartbeatInterval: time.Second,
			reportPanic: func(context.Context, string, string) { reports++ },
		}
		worked, err := executor.RunOnce(t.Context())
		if !worked || !errors.Is(err, safego.ErrPanic) || !errors.Is(err, context.Canceled) || reports != 1 || runtime.calls != 2 {
			t.Fatalf("heartbeat panic was hidden by parser cancellation: worked=%v error=%v reports=%d calls=%d", worked, err, reports, runtime.calls)
		}
		if committer.importID != "import-1" || committer.failure.LeaseToken == "" || committer.failure.Retryable || committer.failure.ErrorCode != "paper_parse_failed" {
			t.Fatalf("heartbeat panic did not finalize its lease without retry: import=%q failure=%#v", committer.importID, committer.failure)
		}
	})
}

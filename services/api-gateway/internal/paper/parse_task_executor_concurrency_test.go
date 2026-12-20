package paper

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type parsePoolRepository struct{ PaperImportRepository }

func (parsePoolRepository) GetPaperImport(_ context.Context, _, importID string) (PaperImportJob, error) {
	return PaperImportJob{ID: importID, RunID: "run-" + importID, Generation: 1, Status: "processing"}, nil
}

func (parsePoolRepository) LoadPaperImportParseRunInput(_ context.Context, _, inputID string) (PaperImportRunBinding, error) {
	return PaperImportRunBinding{ImportID: inputID, RunID: "run-" + inputID, Generation: 1}, nil
}

type blockPaperParseUntilShutdown struct{ started chan<- string }

func (p blockPaperParseUntilShutdown) Parse(ctx context.Context, input DocumentParseRequest, _ func(map[string]any) error) (DocumentParseResponse, error) {
	p.started <- input.RequestID
	<-ctx.Done()
	return DocumentParseResponse{}, ctx.Err()
}

type parsePoolCommitter struct {
	store    workerruntime.Store
	settling chan<- string
	release  <-chan struct{}
}

func (c parsePoolCommitter) CompletePaperImportParseTask(context.Context, string, string, string, PaperImportRunBinding, PaperImportParseResult, int) (PaperImportJob, error) {
	return PaperImportJob{}, errors.New("unexpected success settlement")
}

func (c parsePoolCommitter) FailPaperImportRuntime(ctx context.Context, tenantID, importID string, failure PaperImportRuntimeFailure) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.settling != nil {
		c.settling <- importID
		<-c.release
	}
	_, err := c.store.Fail(ctx, tenantID, failure.TaskID, workerruntime.FailInput{
		LeaseToken: failure.LeaseToken, Retryable: failure.Retryable, ErrorCode: failure.ErrorCode, ErrorDetail: failure.ErrorDetail,
	})
	return err
}

func newParsePoolTask(t *testing.T, store workerruntime.Store, importID string) workerruntime.Task {
	t.Helper()
	task, err := store.CreateTask(t.Context(), "school", "actor", workerruntime.CreateTaskInput{
		TaskType: "paper_parse", QueueName: "paper-parse", SourceType: "paper_import_parse", SourceID: importID,
		IdempotencyKey: "parse:" + importID, PayloadSchemaVersion: "paper-parse.v1",
		Payload: map[string]any{"paper_import_id": importID}, MaxAttempts: 2, RetryBackoffSeconds: 15,
	})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

// 两份导入已进入解析后再停机；第三份必须保留在队列中，前两份须完成本次租约结算。
func TestParseTaskExecutorBoundsConcurrencyAndWaitsForSettlement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		runtime := workerruntime.NewMemoryStore()
		tasks := []workerruntime.Task{
			newParsePoolTask(t, runtime, "import-1"),
			newParsePoolTask(t, runtime, "import-2"),
			newParsePoolTask(t, runtime, "import-3"),
		}
		started, settling := make(chan string, len(tasks)), make(chan string, len(tasks))
		release := make(chan struct{})
		defer func() {
			if release != nil {
				close(release)
			}
		}()
		repository := parsePoolRepository{}
		service := NewDocumentImportService(repository, nil, nil, "", "", time.Minute)
		service.parser = blockPaperParseUntilShutdown{started: started}
		executor := &ParseTaskExecutor{
			service: service, inputs: repository, runtime: runtime,
			committer:  parsePoolCommitter{store: runtime, settling: settling, release: release},
			instanceID: "parse-pool", leaseSeconds: 300, heartbeatInterval: time.Second, pollInterval: time.Second,
		}
		done := make(chan error, 1)
		go func() { done <- executor.Run(ctx, 2, nil) }()
		synctest.Wait()
		if len(started) != 2 {
			t.Fatalf("started %d parses with two slots", len(started))
		}
		active := map[string]bool{<-started: true, <-started: true}
		if len(active) != 2 {
			t.Fatalf("claimed the same import twice: %v", active)
		}
		cancel()
		synctest.Wait()
		if len(started) != 0 || len(settling) != 2 {
			t.Fatalf("shutdown started new work or lost a settlement: started=%d settling=%d", len(started), len(settling))
		}
		select {
		case err := <-done:
			t.Fatalf("executor returned before the leases settled: %v", err)
		default:
		}
		close(release)
		release = nil
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		for _, task := range tasks {
			latest, err := runtime.Get(t.Context(), task.TenantID, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			assertParsePoolTaskQueued(t, latest, active[task.SourceID])
		}
	})
}

type parseRuntimeCancellingOnClaim struct {
	workerruntime.Store
	cancel context.CancelFunc
}

func (s parseRuntimeCancellingOnClaim) ClaimAcrossTenants(ctx context.Context, tenantID string, input workerruntime.ClaimInput) ([]workerruntime.Task, error) {
	tasks, err := s.Store.ClaimAcrossTenants(ctx, tenantID, input)
	s.cancel()
	return tasks, err
}

func (s parseRuntimeCancellingOnClaim) Heartbeat(ctx context.Context, tenantID, taskID string, input workerruntime.HeartbeatInput) (workerruntime.Task, error) {
	if err := ctx.Err(); err != nil {
		return workerruntime.Task{}, err
	}
	return s.Store.Heartbeat(ctx, tenantID, taskID, input)
}

func TestParseTaskExecutorSettlesClaimCommittedAsWorkerStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	runtime := workerruntime.NewMemoryStore()
	task := newParsePoolTask(t, runtime, "import-at-stop")
	executor := &ParseTaskExecutor{
		runtime:    parseRuntimeCancellingOnClaim{Store: runtime, cancel: cancel},
		committer:  parsePoolCommitter{store: runtime},
		instanceID: "parse-pool", leaseSeconds: 300,
	}
	worked, err := executor.RunOnce(ctx)
	if !worked || !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted worker did not finalize its claim: worked=%v err=%v", worked, err)
	}
	latest, err := runtime.Get(t.Context(), task.TenantID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertParsePoolTaskQueued(t, latest, true)
}

func assertParsePoolTaskQueued(t *testing.T, task workerruntime.Task, hadAttempt bool) {
	t.Helper()
	if task.Status != workerruntime.StatusQueued || task.LeaseToken != "" || task.LeaseExpiresAt != nil {
		t.Fatalf("task %q still has a live lease: status=%s, leased=%v", task.ID, task.Status, task.LeaseExpiresAt != nil)
	}
	if hadAttempt {
		if task.AttemptCount != 1 || len(task.Attempts) != 1 || task.Attempts[0].CompletedAt == nil || task.NotBefore == nil {
			t.Fatalf("task %q lost its failure receipt or backoff: attempts=%d, notBefore=%v", task.ID, task.AttemptCount, task.NotBefore)
		}
	} else if task.AttemptCount != 0 || len(task.Attempts) != 0 || task.NotBefore != nil {
		t.Fatalf("task %q was claimed with all slots in use", task.ID)
	}
}

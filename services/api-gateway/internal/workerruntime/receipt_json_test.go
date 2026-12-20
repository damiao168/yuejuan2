package workerruntime

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestInvalidReceiptJSONKeepsAttemptLeased(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		testInvalidReceiptJSON(t, NewMemoryStore(), uuid.NewString())
	})
	t.Run("postgres", func(t *testing.T) {
		database := openClaimTestSchema(t)
		tenantID := uuid.NewString()
		execClaimTestSQL(t, database, `
INSERT INTO tenant (id, tenant_id, name, code, status)
VALUES ($1, $1, 'receipt test', 'receipt-test', 'active')
`, tenantID)
		testInvalidReceiptJSON(t, NewPostgresStore(database), tenantID)
	})
}

func testInvalidReceiptJSON(t *testing.T, store Store, tenantID string) {
	t.Helper()
	ctx := t.Context()
	t.Run("heartbeat", func(t *testing.T) {
		task := claimReceiptTestTask(t, store, tenantID)
		input := HeartbeatInput{
			LeaseToken: task.LeaseToken, WorkerService: task.WorkerService, WorkerInstanceID: task.WorkerInstanceID,
			Progress: map[string]any{"processed": math.NaN()},
		}
		if _, err := store.Heartbeat(ctx, tenantID, task.ID, input); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid heartbeat: got %v, want ErrInvalidInput", err)
		}
		assertReceiptTaskUnchanged(t, store, tenantID, task)
		encodes := 0
		input.Progress = map[string]any{"processed": receiptJSONMarshaler(func() ([]byte, error) {
			encodes++
			return []byte("3"), nil
		})}
		running, err := store.Heartbeat(ctx, tenantID, task.ID, input)
		if err != nil || running.Status != StatusRunning || running.Progress["processed"] != 3.0 || encodes != 1 {
			t.Fatalf("corrected heartbeat: status=%q progress=%v encodes=%d err=%v", running.Status, running.Progress, encodes, err)
		}
	})
	t.Run("creation", func(t *testing.T) {
		sourceID := uuid.NewString()
		// 该数字可以编码，也能存入 JSONB，但运行时无法用 float64 回读。
		input := CreateTaskInput{
			TaskType: "ocr", QueueName: "receipt-test", SourceType: "receipt-test", SourceID: sourceID,
			PayloadSchemaVersion: "test.v1", IdempotencyKey: sourceID,
			Payload: map[string]any{"value": json.Number("1e999")},
		}
		if _, err := store.CreateTask(ctx, tenantID, "", input); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid task payload: got %v, want ErrInvalidInput", err)
		}
		if _, err := store.GetBySource(ctx, tenantID, input.SourceType, sourceID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("invalid task payload still created a task: %v", err)
		}
	})
	t.Run("completion", func(t *testing.T) {
		task := claimReceiptTestTask(t, store, tenantID)
		input := CompleteInput{LeaseToken: task.LeaseToken, ResultSchemaVersion: "test.v1", Result: map[string]any{"score": math.NaN()}}
		if _, err := store.Complete(ctx, tenantID, task.ID, input); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid completion: got %v, want ErrInvalidInput", err)
		}
		assertReceiptTaskUnchanged(t, store, tenantID, task)
		encodes := 0
		input.Result = map[string]any{"score": receiptJSONMarshaler(func() ([]byte, error) {
			encodes++
			return []byte("3"), nil
		})}
		completed, err := store.Complete(ctx, tenantID, task.ID, input)
		if err != nil || completed.Status != StatusSucceeded || completed.Result["score"] != 3.0 || encodes != 1 {
			t.Fatalf("corrected completion: status=%q result=%v encodes=%d err=%v", completed.Status, completed.Result, encodes, err)
		}
		input.Result = map[string]any{"score": 3}
		replayed, err := store.Complete(ctx, tenantID, task.ID, input)
		if err != nil || replayed.Revision != completed.Revision || replayed.ResultPayloadHash != completed.ResultPayloadHash {
			t.Fatalf("completion replay changed receipt: revision=%d err=%v", replayed.Revision, err)
		}
	})
	t.Run("failure", func(t *testing.T) {
		task := claimReceiptTestTask(t, store, tenantID)
		input := FailInput{LeaseToken: task.LeaseToken, ErrorCode: "failed", Retryable: true, ErrorDetail: map[string]any{"diagnostic": json.Number("invalid")}}
		if _, err := store.Fail(ctx, tenantID, task.ID, input); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid failure: got %v, want ErrInvalidInput", err)
		}
		assertReceiptTaskUnchanged(t, store, tenantID, task)
		input.ErrorDetail = map[string]any{"diagnostic": "timeout"}
		if _, err := store.Fail(ctx, tenantID, task.ID, input); err != nil {
			t.Fatalf("corrected failure: %v", err)
		}
		queued, err := store.Get(ctx, tenantID, task.ID)
		if err != nil || queued.Status != StatusQueued || queued.ErrorDetail["diagnostic"] != "timeout" ||
			len(queued.Attempts) != 1 || queued.Attempts[0].CompletedAt == nil || queued.Attempts[0].ErrorDetail["diagnostic"] != "timeout" {
			t.Fatalf("retry and its attempt did not retain the failure detail: status=%q attempts=%v err=%v", queued.Status, queued.Attempts, err)
		}
	})
}

type receiptJSONMarshaler func() ([]byte, error)

func (marshal receiptJSONMarshaler) MarshalJSON() ([]byte, error) {
	return marshal()
}

func claimReceiptTestTask(t *testing.T, store Store, tenantID string) Task {
	t.Helper()
	ctx := t.Context()
	sourceID := uuid.NewString()
	created, err := store.CreateTask(ctx, tenantID, "", CreateTaskInput{
		TaskType: "ocr", QueueName: "receipt-test", SourceType: "receipt-test", SourceID: sourceID,
		PayloadSchemaVersion: "test.v1", IdempotencyKey: sourceID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(ctx, tenantID, ClaimInput{QueueName: "receipt-test", WorkerService: "receipt-test", WorkerInstanceID: "test"}); err != nil {
		t.Fatal(err)
	}
	task, err := store.Get(ctx, tenantID, created.ID)
	if err != nil || task.Status != StatusLeased || len(task.Attempts) != 1 {
		t.Fatalf("expected one leased attempt: status=%q attempts=%v err=%v", task.Status, task.Attempts, err)
	}
	return task
}

func assertReceiptTaskUnchanged(t *testing.T, store Store, tenantID string, before Task) {
	t.Helper()
	after, err := store.Get(t.Context(), tenantID, before.ID)
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("invalid receipt changed the leased task: status=%q revision=%d attempts=%v err=%v", after.Status, after.Revision, after.Attempts, err)
	}
}

func TestPostgresReadWorkerTaskRejectsNonObjectJSON(t *testing.T) {
	database := openClaimTestSchema(t)
	store := NewPostgresStore(database)
	tenantID := uuid.NewString()
	execClaimTestSQL(t, database, `
INSERT INTO tenant (id, tenant_id, name, code, status)
VALUES ($1, $1, 'receipt test', 'receipt-test', 'active')
`, tenantID)
	task := claimReceiptTestTask(t, store, tenantID)
	// JSONB 接受数组和 null；只有历史 null 可按空对象读取。
	for _, column := range []string{"payload", "result", "progress", "error_detail"} {
		t.Run(column, func(t *testing.T) {
			execClaimTestSQL(t, database, "UPDATE agent_worker_task SET "+column+"='[]' WHERE id=$1", task.ID)
			_, err := store.Get(t.Context(), tenantID, task.ID)
			if err == nil || !strings.Contains(err.Error(), "worker task "+column) {
				t.Fatalf("read non-object %s: %v", column, err)
			}
			execClaimTestSQL(t, database, "UPDATE agent_worker_task SET "+column+"='null' WHERE id=$1", task.ID)
		})
	}
	execClaimTestSQL(t, database, "UPDATE agent_worker_task_attempt SET error_detail='null' WHERE task_id=$1", task.ID)
	read, err := store.Get(t.Context(), tenantID, task.ID)
	if err != nil || read.Payload == nil || read.Result == nil || read.Progress == nil || read.ErrorDetail == nil ||
		len(read.Attempts) != 1 || read.Attempts[0].ErrorDetail != nil {
		t.Fatalf("historical null worker task: status=%q attempts=%v err=%v", read.Status, read.Attempts, err)
	}
	execClaimTestSQL(t, database, "UPDATE agent_worker_task_attempt SET error_detail='[]' WHERE task_id=$1", task.ID)
	_, err = store.Get(t.Context(), tenantID, task.ID)
	if err == nil || !strings.Contains(err.Error(), "worker attempt error_detail") {
		t.Fatalf("read non-object attempt error detail: %v", err)
	}
}

func TestCanonicalResultJSONPreservesStoredFingerprintFormat(t *testing.T) {
	result := map[string]any{"z": json.RawMessage(` { "x": "<" } `), "a": "中文"}
	// 已存回执用旧版封装的原字节计算散列，字段顺序和转义都要兼容。
	want := `{"schema":"test\u003cv1","payload":{"a":"中文","z":{"x":"\u003c"}}}`
	got, err := CanonicalResultJSON("test<v1", result)
	if err != nil || string(got) != want {
		t.Fatalf("canonical result = %s, err=%v, want %s", got, err, want)
	}
	null, err := CanonicalResultJSON("test.v1", nil)
	if err != nil || string(null) != `{"schema":"test.v1","payload":null}` {
		t.Fatalf("canonical null result = %s, err=%v", null, err)
	}
}

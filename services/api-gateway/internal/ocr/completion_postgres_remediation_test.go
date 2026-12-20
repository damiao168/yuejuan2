package ocr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func ocrCompletionRemediationDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated PostgreSQL is not configured")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	admin := stdlib.OpenDB(*cfg)
	schema := "ocr_completion_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams["search_path"] = schema + ",public"
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() {
		db.Close()
		_, err := admin.Exec("DROP SCHEMA " + schema + " CASCADE")
		if err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	for _, table := range []string{"ocr_task", "ocr_result", "submission_page", "agent_worker_task", "agent_worker_task_attempt", "agent_worker_heartbeat"} {
		if _, err := db.ExecContext(ctx, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, "ALTER TABLE ocr_task DROP COLUMN IF EXISTS completion_payload_hash CASCADE"); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../../migrations/000211_ocr_completion_payload_hash.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(migration)); err != nil {
		t.Fatal(err)
	}
	return ctx, db
}

func TestPostgresCompletionReplaysOriginalPrecisionAndOrder(t *testing.T) {
	ctx, db := ocrCompletionRemediationDB(t)
	tenant, actor, submission, page, taskID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO submission_page(id,tenant_id,submission_id,file_asset_id,page_no,status) VALUES($1,$2,$3,$4,1,'accepted')`, page, tenant, submission, uuid.NewString())
	exec(`INSERT INTO ocr_task(id,tenant_id,submission_id,status,engine,engine_version,min_confidence,requested_by) VALUES($1,$2,$3,'queued','fixture','v1',.8,$4)`, taskID, tenant, submission, actor)
	input := completionRemediationInput()
	for i := range input.Results {
		input.Results[i].SubmissionPageID = page
	}
	store := NewPostgresStore(db)
	// 原查询要求 PostgreSQL 的 UUID 文本形式。索引化后仍不把其他租户或非规范写法当作命中。
	compactTaskID := strings.ReplaceAll(taskID, "-", "")
	if _, err := store.StartTask(ctx, tenant, compactTaskID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("start accepted a noncanonical task ID: %v", err)
	}
	if _, err := store.GetTask(ctx, uuid.NewString(), taskID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get found a task in another tenant: %v", err)
	}
	if _, err := store.StartTask(ctx, tenant, taskID); err != nil {
		t.Fatal(err)
	}
	runtime := workerruntime.NewPostgresStore(db)
	_, err := runtime.CreateTask(ctx, tenant, actor, workerruntime.CreateTaskInput{TaskType: "ocr", QueueName: "ocr", SourceType: "ocr_task", SourceID: taskID, IdempotencyKey: taskID, PayloadSchemaVersion: "fixture-v1"})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := runtime.Claim(ctx, tenant, workerruntime.ClaimInput{QueueName: "ocr", WorkerService: "ocr-worker", WorkerInstanceID: "synthetic", Limit: 1, LeaseSeconds: 300})
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim: %#v %v", claimed, err)
	}
	input.RuntimeTaskID, input.RuntimeLeaseToken = claimed[0].ID, claimed[0].LeaseToken
	coordinator := newAtomicRuntimeCoordinator(store, runtime)
	invalidPage := input
	invalidPage.Results = append([]ResultInput(nil), input.Results...)
	invalidPage.Results[0].SubmissionPageID = strings.ReplaceAll(page, "-", "")
	if _, _, err := coordinator.CompleteTask(ctx, tenant, taskID, invalidPage); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("completion accepted a noncanonical page ID: %v", err)
	}
	// 在 Runtime attempt 提交时注入故障，此时 OCR 来源和结果已经写入事务，必须一起回滚。
	exec(`CREATE FUNCTION reject_ocr_receipt_attempt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'synthetic ocr attempt failure'; END $$`)
	exec(`CREATE TRIGGER reject_ocr_receipt_attempt BEFORE UPDATE ON agent_worker_task_attempt
FOR EACH ROW WHEN (NEW.status='succeeded') EXECUTE FUNCTION reject_ocr_receipt_attempt()`)
	if _, _, err := coordinator.CompleteTask(ctx, tenant, taskID, input); err == nil || !strings.Contains(err.Error(), "synthetic ocr attempt failure") {
		t.Fatalf("completion did not reach injected failure: %v", err)
	}
	sourceBefore, err := store.GetTask(ctx, tenant, taskID)
	if err != nil || sourceBefore.Status != "processing" || len(sourceBefore.Results) != 0 {
		t.Fatalf("completion was not rolled back: status=%s results=%d err=%v", sourceBefore.Status, len(sourceBefore.Results), err)
	}
	exec(`DROP TRIGGER reject_ocr_receipt_attempt ON agent_worker_task_attempt`)
	var responses [2]Task
	var replayed [2]bool
	t.Run("concurrent", func(t *testing.T) {
		for i, label := range []string{"first", "second"} {
			t.Run(label, func(t *testing.T) {
				t.Parallel()
				task, replay, err := coordinator.CompleteTask(ctx, tenant, taskID, input)
				if err != nil {
					t.Fatal(err)
				}
				responses[i], replayed[i] = task, replay
			})
		}
	})
	if replayed[0] == replayed[1] || !reflect.DeepEqual(responses[0], responses[1]) {
		t.Fatalf("concurrent results were not one apply and one replay: replayed=%v", replayed)
	}
	completed := responses[0]
	if completed.Results[0].Confidence != .9123 && completed.Results[0].Confidence != .9235 {
		t.Fatalf("fixture did not exercise numeric precision: %#v", completed.Results)
	}
	for i := 0; i < 2; i++ {
		if got, replayed, err := coordinator.CompleteTask(ctx, tenant, taskID, input); err != nil || !replayed || !reflect.DeepEqual(got, completed) {
			t.Fatalf("original retry %d: %v", i, err)
		}
		input.Results[0], input.Results[1] = input.Results[1], input.Results[0]
	}
	changed := input
	changed.Results = append([]ResultInput(nil), input.Results...)
	changed.Results[0].Confidence += .000001
	if _, _, err := coordinator.CompleteTask(ctx, tenant, taskID, changed); !errors.Is(err, ErrResultConflict) {
		t.Fatalf("new hash accepted subprecision change: %v", err)
	}
	accepted, err := runtime.Get(ctx, tenant, input.RuntimeTaskID)
	if err != nil || accepted.ResultSchemaVersion != runtimeResultReceiptSchema || len(accepted.Result) != 6 {
		t.Fatalf("expected only OCR summary and response digest: %v (version %q)", err, accepted.ResultSchemaVersion)
	}
	legacy := runtimeCompleteInput(completed, input.RuntimeLeaseToken)
	legacyJSON, err := json.Marshal(legacy.Result)
	if err != nil {
		t.Fatal(err)
	}
	legacyHash, err := workerruntime.ResultPayloadHash(legacy.ResultSchemaVersion, legacy.Result)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE agent_worker_task SET result=$2::jsonb,result_schema_version=$3,result_payload_hash=$4,
 lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, input.RuntimeTaskID, legacyJSON, legacy.ResultSchemaVersion, legacyHash)
	exec(`UPDATE ocr_task SET completion_payload_hash=NULL WHERE id=$1`, taskID)
	if _, replayed, err := coordinator.CompleteTask(ctx, tenant, taskID, input); err != nil || !replayed {
		t.Fatalf("historical four-decimal replay: %v", err)
	}
	changed = input
	changed.Results = append([]ResultInput(nil), input.Results...)
	changed.Results[0].Text = "changed"
	if _, _, err := coordinator.CompleteTask(ctx, tenant, taskID, changed); !errors.Is(err, ErrResultConflict) {
		t.Fatalf("historical task accepted changed text: %v", err)
	}
	// 旧回执可读时仍接受原载荷。存量结果被删除或维护重写后拒绝，不返回变化后的识别结果。
	exec(`UPDATE ocr_result SET created_at=created_at+interval '1 minute' WHERE ocr_task_id=$1 AND text='first'`, taskID)
	if _, _, err := coordinator.CompleteTask(ctx, tenant, taskID, input); !errors.Is(err, ErrResultConflict) {
		t.Fatalf("historical replay accepted a changed source response: %v", err)
	}
	currentJSON, err := json.Marshal(accepted.Result)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE agent_worker_task SET result=$2::jsonb,result_schema_version=$3,result_payload_hash=$4 WHERE id=$1`, input.RuntimeTaskID, currentJSON, accepted.ResultSchemaVersion, accepted.ResultPayloadHash)
	if _, _, err := coordinator.CompleteTask(ctx, tenant, taskID, input); !errors.Is(err, ErrResultConflict) {
		t.Fatalf("v2 receipt accepted a changed source response: %v", err)
	}
}

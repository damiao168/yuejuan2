package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestCaptureFileWorkerCompletionReplaysOriginalLease(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is not set")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)
	e2eActivatePostgresDemoUsers(t, db, []string{"tenant_admin"})
	router := e2ePostgresRouter(db)
	adminToken := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	fixture := e2eCreateStory056AcceptanceFixture(t, db, router, adminToken, "capture-completion-replay")
	ctx := t.Context()
	worker := auth.LocalWorkerInput{Username: "capture_completion_worker", Password: "SyntheticCapture321!", RoleCode: auth.RolePageProcessingWorker}
	if err := auth.NewPostgresStore(db).ProvisionLocalWorkers(ctx, []auth.LocalWorkerInput{worker}); err != nil {
		t.Fatal(err)
	}
	login := story056JSON(t, map[string]string{"tenant_code": "platform", "username": worker.Username, "password": worker.Password, "client_type": "service"})
	workerToken := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", login, http.StatusOK), "access_token")
	asset, err := files.NewPostgresStore(db).Get(ctx, fixture.TenantID, fixture.PaperFileAssetID)
	if err != nil || asset.ExamID != fixture.ExamID {
		t.Fatalf("load exam source file: %+v %v", asset, err)
	}
	batch := e2ePostJSON(t, router, http.MethodPost, "/api/v1/exams/"+fixture.ExamID+"/capture-batches", adminToken,
		`{"name":"Capture completion replay","source_type":"web_upload","idempotency_key":"capture-replay-batch"}`, http.StatusCreated)["batch"].(map[string]any)
	batchID := e2eString(t, batch, "id")
	batchPath := "/api/v1/capture-batches/" + batchID
	file := e2ePostJSON(t, router, http.MethodPost, batchPath+"/files", adminToken,
		story056JSON(t, map[string]string{"file_asset_id": asset.ID, "idempotency_key": "capture-replay-file"}), http.StatusCreated)["file"].(map[string]any)
	fileID := e2eString(t, file, "id")
	e2ePostJSON(t, router, http.MethodPost, batchPath+"/process", adminToken, `{}`, http.StatusOK)
	claim := func(instance string) map[string]any {
		t.Helper()
		body := story056JSON(t, workerruntime.ClaimInput{QueueName: "page-processing", WorkerService: "page-processing", WorkerInstanceID: instance, Limit: 1, LeaseSeconds: 300})
		tasks := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/worker/tasks/claim", workerToken, body, http.StatusOK)["tasks"].([]any)
		if len(tasks) != 1 || tasks[0].(map[string]any)["source_id"] != fileID {
			t.Fatalf("claim did not lease the capture task: %+v", tasks)
		}
		return tasks[0].(map[string]any)
	}
	first := claim("capture-replay-first")
	taskID := e2eString(t, first, "id")
	if _, err := db.ExecContext(ctx, `UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE tenant_id=$1 AND id=$2`, fixture.TenantID, taskID); err != nil {
		t.Fatal(err)
	}
	winningAttempt := claim("capture-replay-winner")
	winningLease := e2eString(t, winningAttempt, "lease_token")
	staleLease := e2eString(t, first, "lease_token")
	if winningAttempt["id"] != taskID || winningLease == staleLease {
		t.Fatalf("replacement worker did not take over the expired lease: %+v", winningAttempt)
	}
	input := capture.FileResultInput{
		TaskID: taskID, LeaseToken: winningLease, ResultVersion: "capture-replay-v1", DurationMS: 12,
		OriginalPageCount: 1, Pages: []capture.DecodedPageInput{{SourceIndex: 1, FileAssetID: asset.ID, SHA256: asset.HashSHA256, Width: 1000, Height: 1400}},
	}
	path := "/api/v1/internal/capture/files/" + fileID + "/result"
	headers := map[string]string{
		workerruntime.TaskIDHeader: taskID, workerruntime.TaskLeaseHeader: winningLease,
		workerruntime.WorkerServiceHeader: "page-processing", workerruntime.WorkerInstanceIDHeader: "capture-replay-winner",
	}
	runtime := workerruntime.NewPostgresStore(db)
	assertResult := func(status int, result capture.FileResultInput, headers map[string]string) map[string]any {
		t.Helper()
		return e2ePostJSON(t, router, http.MethodPost, path, workerToken, story056JSON(t, result), status, headers)
	}
	accepted := e2eSubmitConcurrentCaptureResult(t, db, router, fixture.TenantID, batchID, path, workerToken, headers, input)
	if accepted["file"].(map[string]any)["status"] != "completed" {
		t.Fatalf("file completion was not projected: %+v", accepted)
	}
	receipt, err := runtime.Get(ctx, fixture.TenantID, taskID)
	if err != nil || receipt.Status != workerruntime.StatusSucceeded || receipt.ResultPayloadHash == "" ||
		len(receipt.Attempts) != 2 || receipt.Attempts[0].Status != "lease_expired" || receipt.Attempts[1].Status != workerruntime.StatusSucceeded {
		t.Fatalf("unexpected task receipt: %+v %v", receipt, err)
	}
	// 租约再次超时后模拟丢失提交响应。相同结果只读已落地的回执，首次记录的耗时也保持不变。
	if _, err := db.ExecContext(ctx, `UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE tenant_id=$1 AND id=$2`, fixture.TenantID, taskID); err != nil {
		t.Fatal(err)
	}
	batchBefore := e2eGetJSON(t, router, batchPath, adminToken, http.StatusOK)
	replay := input
	replay.DurationMS++
	if got := assertResult(http.StatusOK, replay, headers); !reflect.DeepEqual(got, accepted) {
		t.Fatalf("lost-response retry changed file response: got %+v want %+v", got, accepted)
	}
	keyedHeaders := maps.Clone(headers)
	keyedHeaders["Idempotency-Key"] = "capture-replay-optional"
	if got := assertResult(http.StatusOK, replay, keyedHeaders); !reflect.DeepEqual(got, accepted) {
		t.Fatalf("optional transport key changed durable receipt replay: got %+v want %+v", got, accepted)
	}
	staleHeaders := maps.Clone(keyedHeaders)
	staleHeaders[workerruntime.TaskLeaseHeader], staleHeaders[workerruntime.WorkerInstanceIDHeader] = staleLease, "capture-replay-first"
	assertResult(http.StatusForbidden, replay, staleHeaders)
	wrongInstance := maps.Clone(keyedHeaders)
	wrongInstance[workerruntime.WorkerInstanceIDHeader] = "capture-replay-first"
	assertResult(http.StatusForbidden, replay, wrongInstance)
	badBody := replay
	badBody.LeaseToken = staleLease
	assertResult(http.StatusForbidden, badBody, keyedHeaders)
	badBody = replay
	badBody.TaskID = fixture.ExamID
	assertResult(http.StatusForbidden, badBody, keyedHeaders)
	changed := replay
	changed.DecoderProfile = "different-profile"
	conflict := assertResult(http.StatusConflict, changed, keyedHeaders)
	if conflict["error"].(map[string]any)["code"] != "capture_worker_result_conflict" {
		t.Fatalf("changed result failed before strict receipt comparison: %+v", conflict)
	}
	e2eExpectStatus(t, router, http.MethodPost, "/api/v1/internal/capture/files/"+fileID+"/fail", workerToken, `{}`, http.StatusForbidden, headers)
	saved, err := runtime.Get(ctx, fixture.TenantID, taskID)
	if err != nil || saved.Revision != receipt.Revision || saved.DurationMS != receipt.DurationMS || saved.ResultPayloadHash != receipt.ResultPayloadHash ||
		!reflect.DeepEqual(saved.Attempts, receipt.Attempts) {
		t.Fatalf("retries changed the committed receipt: %+v %v", saved, err)
	}
	if batchAfter := e2eGetJSON(t, router, batchPath, adminToken, http.StatusOK); !reflect.DeepEqual(batchAfter, batchBefore) {
		t.Fatalf("retry changed capture projection: got %+v want %+v", batchAfter, batchBefore)
	}
	var auditCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE tenant_id=$1 AND action='capture_file.decoded' AND target_id=$2`, fixture.TenantID, fileID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("expected one audit for initial completion and its retries, got %d: %v", auditCount, err)
	}
}

func e2eSubmitConcurrentCaptureResult(t *testing.T, db *sql.DB, router http.Handler, tenantID, batchID, path, token string, headers map[string]string, result capture.FileResultInput) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	batchLock, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer batchLock.Rollback()
	// 先持有批次锁，让两个 HTTP 请求都完成租约读取并停在写入事务内，此时它们看到的仍是同一个进行中任务。
	if _, err := batchLock.ExecContext(ctx, `SELECT id FROM capture_batch WHERE tenant_id=$1 AND id=$2 FOR UPDATE`, tenantID, batchID); err != nil {
		t.Fatal(err)
	}
	body := story056JSON(t, result)
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			for key, value := range headers {
				req.Header.Set(key, value)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			responses <- rec
		}()
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting int
		if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_stat_activity
WHERE datname=current_database() AND wait_event_type='Lock'
  AND query LIKE '%FROM capture_batch b JOIN capture_file f%FOR UPDATE OF b'
`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting == 2 {
			break
		}
		select {
		case premature := <-responses:
			t.Fatalf("callback returned before the batch lock was released: %d %s", premature.Code, premature.Body.String())
		case <-ctx.Done():
			t.Fatalf("did not observe both callbacks waiting for the batch lock: %v", ctx.Err())
		case <-ticker.C:
		}
	}
	if err := batchLock.Commit(); err != nil {
		t.Fatal(err)
	}
	var accepted map[string]any
	for range 2 {
		select {
		case response := <-responses:
			if response.Code != http.StatusOK {
				t.Fatalf("concurrent callback expected HTTP 200, got %d %s", response.Code, response.Body.String())
			}
			var got map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if accepted != nil && !reflect.DeepEqual(got, accepted) {
				t.Fatalf("concurrent callback returned a different file: got %+v want %+v", got, accepted)
			}
			accepted = got
		case <-ctx.Done():
			t.Fatalf("waiting for concurrent callback response: %v", ctx.Err())
		}
	}
	return accepted
}

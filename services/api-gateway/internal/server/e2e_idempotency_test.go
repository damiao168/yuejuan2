package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/outbox"
)

func TestRequestIdempotencyWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is not set; skipping PostgreSQL idempotency workflow")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)

	var tenantID, actorID string
	if err := db.QueryRow(`
SELECT t.id::text,u.id::text
FROM tenant t
JOIN app_user u ON u.tenant_id=t.id
WHERE t.code='demo' AND u.username='tenant_admin'
LIMIT 1`).Scan(&tenantID, &actorID); err != nil {
		t.Fatalf("lookup idempotency test identity: %v", err)
	}

	store := idempotency.NewPostgresStore(db)
	input := idempotency.BeginInput{
		TenantID:    tenantID,
		ActorID:     actorID,
		Method:      "POST",
		Route:       "/api/v1/exams",
		Key:         "e2e-" + time.Now().UTC().Format("20060102150405.000000000"),
		RequestHash: "request-hash-a",
		ExpiresAt:   time.Now().UTC().Add(time.Hour),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	owner := assertConcurrentIdempotencyOwnership(t, ctx, store, input)

	body := []byte(`{"exam":{"id":"stable-result"}}`)
	if err := store.Complete(ctx, input.WithReservation(owner), 201, map[string]string{"Content-Type": "application/json"}, body); err != nil {
		t.Fatalf("complete idempotent operation: %v", err)
	}
	record, execute, err := store.Begin(ctx, input)
	if err != nil || execute {
		t.Fatalf("expected completed replay, execute=%v err=%v", execute, err)
	}
	if record.ResponseStatus != 201 || string(record.ResponseBody) != string(body) {
		t.Fatalf("unexpected replay record: %#v", record)
	}

	conflict := input
	conflict.RequestHash = "request-hash-b"
	if _, _, err := store.Begin(ctx, conflict); !errors.Is(err, idempotency.ErrKeyConflict) {
		t.Fatalf("changed request with reused key must conflict, got %v", err)
	}

	assertStaleIdempotencyOwnership(t, ctx, db, store, input)
	assertIdempotencyExpiryAndCleanup(t, ctx, db, store, input)
	assertResourceCommandPostgresReplayVersions(t, ctx, db, store, tenantID, actorID)
}

func assertResourceCommandPostgresReplayVersions(t *testing.T, ctx context.Context, db *sql.DB, store *idempotency.PostgresStore, tenantID, actorID string) {
	t.Helper()
	// 使用正式资源门禁、权限中间件和 PostgreSQL 回执存储。会话身份、资源归属和业务响应由测试提供。
	for _, tc := range []struct{ name, route, path, kind, id, permission, body string }{
		{"create-capture", "POST /api/v1/exams/{examId}/capture-batches", "/api/v1/exams/synthetic-exam/capture-batches", "exam", "synthetic-exam", "capture:manage", `{"name":"synthetic test"}`},
		{"complete-collection", "POST /api/v1/exams/{examId}/complete-collection", "/api/v1/exams/synthetic-exam/complete-collection", "exam", "synthetic-exam", "capture:manage", `{"revision":4,"idempotency_key":"synthetic-collection-command"}`},
		{"process-capture", "POST /api/v1/capture-batches/{id}/process", "/api/v1/capture-batches/synthetic-batch/process", "capture_batch", "synthetic-batch", "capture:manage", `{}`},
		{"start-scoring", "POST /api/v1/exams/{examId}/scoring-runs", "/api/v1/exams/synthetic-exam/scoring-runs", "exam", "synthetic-exam", permissionGradingManage, `{"idempotency_key":"synthetic-score-run"}`},
		{"cancel-paper-import", "POST /api/v1/paper-imports/{id}/cancel", "/api/v1/paper-imports/synthetic-import/cancel?expected_generation=1", "paper_import", "synthetic-import", permissionExamManage, ""},
		{"enqueue-ocr", "POST /api/v1/submissions/{id}/ocr-tasks", "/api/v1/submissions/synthetic-submission/ocr-tasks", "submission", "synthetic-submission", permissionOCRManage, `{"engine":"paddleocr"}`},
		{"confirm-grades", "POST /api/v1/exams/{examId}/confirm-grades", "/api/v1/exams/synthetic-exam/confirm-grades", "exam", "synthetic-exam", permissionScoreManage, `{"reason":"synthetic confirmation"}`},
		{"reprint-sheet", "POST /api/v1/answer-sheet-print-sheets/{id}/reprint", "/api/v1/answer-sheet-print-sheets/synthetic-sheet/reprint", "answer_sheet_print_sheet", "synthetic-sheet", permissionExamManage, `{"reason":"synthetic reprint","idempotency_key":"synthetic-original"}`},
		{"export-exam-report", "POST /api/v1/exams/{examId}/reports/export", "/api/v1/exams/synthetic-exam/reports/export", "exam", "synthetic-exam", "report:export", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const schoolID = "synthetic-school"
			user := auth.User{ID: actorID, TenantID: tenantID, Roles: []string{"school_admin"}, Permissions: []string{tc.permission},
				DataScope: map[string]any{"scope": "school", "school_id": schoolID}}
			scope, err := auth.ResolveDeclaredAccessScope(user)
			if err != nil {
				t.Fatal(err)
			}
			boundaryFor := func(id string) auth.ResourceBoundary {
				boundary := auth.ResourceBoundary{TenantID: tenantID, SchoolID: schoolID, ExamID: "synthetic-exam", ClassIDs: []string{"class-a", "class-b"}}
				if tc.kind == "exam" {
					boundary.ExamID = id
				}
				switch tc.kind {
				case "submission":
					boundary.SubmissionID, boundary.StudentID = id, "synthetic-student"
				case "answer_sheet_print_sheet":
					boundary.StudentID = "synthetic-student"
				}
				return boundary
			}
			boundaries := auth.NewMemoryStore()
			boundary := boundaryFor(tc.id)
			otherID := "other-" + tc.id
			boundaries.AddResourceBoundary(tc.kind, tc.id, boundary)
			boundaries.AddResourceBoundary(tc.kind, otherID, boundaryFor(otherID))

			result := `{"id":"synthetic-` + tc.name + `"}`
			calls := 0
			endpoint := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				if _, err := w.Write([]byte(result)); err != nil {
					t.Fatal(err)
				}
			})
			router := func(writeV2 bool) *http.ServeMux {
				mux := http.NewServeMux()
				command := idempotency.Middleware(store, idempotency.Options{Enforce: true, ResourceHashV2: writeV2})(endpoint)
				guarded := auth.RequirePermission(tc.permission)(command)
				if tc.permission == permissionScoreManage || tc.name == "export-exam-report" {
					guarded = auth.RequireManagedRequestResourceBoundary(boundaries)(guarded)
				}
				mux.Handle(tc.route, auth.RequireRequestResourceBoundary(boundaries)(guarded))
				return mux
			}
			v1, v2 := router(false), router(true)
			request := func(entry http.Handler, key, path, payload string, status int, replay string) {
				t.Helper()
				r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(payload))
				r.Header.Set(idempotency.Header, key)
				r = r.WithContext(auth.WithAccessScope(auth.WithUser(ctx, user), scope))
				w := httptest.NewRecorder()
				entry.ServeHTTP(w, r)
				if w.Code != status || w.Header().Get("Idempotency-Replayed") != replay || (w.Body.String() == result) != (status == http.StatusCreated) {
					t.Fatalf("receipt %s %s: status=%d replay=%q body=%q", key, path, w.Code, w.Header().Get("Idempotency-Replayed"), w.Body.String())
				}
			}
			// 所有路由共用两个键，响应按路由区分。相同键在同路由内仍绑定原资源和请求。
			const oldKey, newKey = "synthetic-v1", "synthetic-v2"
			changedBody := `{"changed":true}`
			if tc.kind == "answer_sheet_print_sheet" {
				// 补印台账使用 JSON 内的键，传输层重放仍须绑定整个原始请求体。
				changedBody = strings.Replace(tc.body, "synthetic-original", "synthetic-replacement", 1)
			}
			if tc.name == "complete-collection" {
				changedBody = strings.Replace(tc.body, `"revision":4`, `"revision":5`, 1)
			}
			request(v1, oldKey, tc.path, tc.body, http.StatusCreated, "false")
			request(v2, oldKey, tc.path, tc.body, http.StatusCreated, "true")
			request(v2, oldKey, tc.path, changedBody, http.StatusConflict, "")
			request(v2, newKey, tc.path, tc.body, http.StatusCreated, "false")
			request(v2, newKey, tc.path, changedBody, http.StatusConflict, "")
			if tc.name == "complete-collection" {
				// 领域键与 HTTP 头可独立变化。同头换正文键不能取回原收卷结果。
				changedCommand := strings.Replace(tc.body, "synthetic-collection-command", "other-collection-command", 1)
				request(v2, oldKey, tc.path, changedCommand, http.StatusConflict, "")
				request(v2, newKey, tc.path, changedCommand, http.StatusConflict, "")
			}
			request(v2, newKey, strings.Replace(tc.path, tc.id, otherID, 1), tc.body, http.StatusConflict, "")
			if tc.kind == "paper_import" {
				changedGeneration := strings.Replace(tc.path, "expected_generation=1", "expected_generation=2", 1)
				request(v2, oldKey, changedGeneration, tc.body, http.StatusConflict, "")
				request(v2, newKey, changedGeneration, tc.body, http.StatusConflict, "")
			}

			// 无关分派变化时旧收据仍严格匹配完整授权。关闭新写后，v2 仍可按同一资源边界重放。
			scope.ReviewTaskIDs = []string{"unrelated-review-task"}
			boundary.ClassIDs = []string{"class-b", "class-a"}
			boundaries.AddResourceBoundary(tc.kind, tc.id, boundary)
			request(v1, newKey, tc.path, tc.body, http.StatusCreated, "true")
			request(v2, oldKey, tc.path, tc.body, http.StatusConflict, "")
			boundary.ClassIDs = []string{"class-c"}
			boundaries.AddResourceBoundary(tc.kind, tc.id, boundary)
			request(v2, newKey, tc.path, tc.body, http.StatusConflict, "")
			boundaries.AddResourceBoundary(tc.kind, tc.id, boundaryFor(tc.id))
			user.Permissions = nil
			request(v1, oldKey, tc.path, tc.body, http.StatusForbidden, "")
			request(v2, newKey, tc.path, tc.body, http.StatusForbidden, "")
			user.Permissions = []string{tc.permission}
			boundary.SchoolID = "other-school"
			boundaries.AddResourceBoundary(tc.kind, tc.id, boundary)
			request(v2, newKey, tc.path, tc.body, http.StatusForbidden, "")
			if calls != 2 {
				t.Fatalf("expected only two initial command executions, got %d", calls)
			}
			var completed, storedV1, storedV2 int
			if err := db.QueryRowContext(ctx, `SELECT count(*),
       count(*) FILTER (WHERE idempotency_key=$4 AND request_hash ~ '^[0-9a-f]{64}$'),
       count(*) FILTER (WHERE idempotency_key=$5 AND request_hash ~ '^v2:[0-9a-f]{64}$')
FROM idempotency_record WHERE tenant_id=$1 AND actor_id=$2 AND method='POST' AND route=$3 AND state='completed'`,
				tenantID, actorID, tc.route, oldKey, newKey).Scan(&completed, &storedV1, &storedV2); err != nil || completed != 2 || storedV1 != 1 || storedV2 != 1 {
				t.Fatalf("expected v1 and v2 receipts for this route: completed=%d v1=%d v2=%d error=%v", completed, storedV1, storedV2, err)
			}
		})
	}
}

func assertStaleIdempotencyOwnership(t *testing.T, ctx context.Context, db *sql.DB, store *idempotency.PostgresStore, input idempotency.BeginInput) {
	t.Helper()
	recovery := input
	recovery.Key += "-recovery"
	original, execute, err := store.Begin(ctx, recovery)
	if err != nil || !execute {
		t.Fatalf("reserve recoverable operation: execute=%v err=%v", execute, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE idempotency_record SET updated_at=now()-interval '10 minutes'
	WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND method=$3 AND route=$4 AND idempotency_key=$5`, recovery.TenantID, recovery.ActorID, recovery.Method, recovery.Route, recovery.Key); err != nil {
		t.Fatalf("age interrupted reservation: %v", err)
	}
	recovery.AllowTakeover = true
	recovery.StaleBefore = time.Now().UTC().Add(-2 * time.Minute)
	reclaimed, execute, err := store.Begin(ctx, recovery)
	if err != nil || !execute {
		t.Fatalf("stale interrupted operation should be reclaimed: execute=%v err=%v", execute, err)
	}
	// 接管后保留原指纹。先模拟旧请求迟到的完成和取消，再由接管者完成并重放。
	oldOwner := recovery.WithReservation(original)
	if err := store.Complete(ctx, oldOwner, 201, map[string]string{}, []byte("obsolete")); !errors.Is(err, idempotency.ErrKeyConflict) {
		t.Fatalf("late completion must be rejected: %v", err)
	}
	if err := store.Abort(ctx, oldOwner); err != nil {
		t.Fatalf("late abort must be a no-op: %v", err)
	}
	if _, _, err := store.Begin(ctx, recovery); !errors.Is(err, idempotency.ErrInProgress) {
		t.Fatalf("late operations disturbed current reservation: %v", err)
	}
	if err := store.Complete(ctx, recovery.WithReservation(reclaimed), 201, map[string]string{}, []byte("current")); err != nil {
		t.Fatalf("current owner could not complete: %v", err)
	}
	if replay, execute, err := store.Begin(ctx, recovery); err != nil || execute || replay.ResponseStatus != 201 || string(replay.ResponseBody) != "current" {
		t.Fatalf("current receipt was not preserved: record=%#v execute=%v err=%v", replay, execute, err)
	}
}

func assertIdempotencyExpiryAndCleanup(t *testing.T, ctx context.Context, db *sql.DB, store *idempotency.PostgresStore, input idempotency.BeginInput) {
	t.Helper()
	for _, state := range []string{"completed", "processing"} {
		expired := input
		expired.Key += "-expired-" + state
		expired.ExpiresAt = time.Now().Add(-time.Hour)
		owner, execute, err := store.Begin(ctx, expired)
		if err != nil || !execute {
			t.Fatalf("reserve expiring %s: execute=%v err=%v", state, execute, err)
		}
		if state == "completed" {
			if err := store.Complete(ctx, expired.WithReservation(owner), 201, map[string]string{}, []byte("original")); err != nil {
				t.Fatalf("complete expiring response: %v", err)
			}
		}
		replacement := expired
		replacement.ExpiresAt = input.ExpiresAt
		replacement.RequestHash = "replacement"
		// 同键 TTL 到期时可立即使用，不需要等待后台清理。非恢复命令沿用原来的预留过期行为。
		if record, execute, err := store.Begin(ctx, replacement); err != nil || !execute || record.State != "processing" || len(record.ResponseBody) != 0 {
			t.Fatalf("replace expired %s: record=%#v execute=%v err=%v", state, record, execute, err)
		}
	}

	recoverable := input
	recoverable.Key += "-frozen"
	recoverable.AllowTakeover = true
	recoverable.RequestBody = []byte(`{"frozen":true}`)
	recoverable.ExpiresAt = time.Now().Add(-time.Hour)
	if _, execute, err := store.Begin(ctx, recoverable); err != nil || !execute {
		t.Fatalf("reserve expiring recoverable command: execute=%v err=%v", execute, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO idempotency_record(tenant_id,actor_id,method,route,idempotency_key,request_hash,state,expires_at)
SELECT $1,$2,$3,$4,$5 || n,'expired','completed',now()-interval '1 hour'
FROM generate_series(1,1002) AS n`, input.TenantID, input.ActorID, input.Method, input.Route, input.Key+"-cleanup-"); err != nil {
		t.Fatalf("insert expired cache entries: %v", err)
	}
	locked, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Rollback()
	var lockID string
	if err := locked.QueryRowContext(ctx, `
SELECT id FROM idempotency_record WHERE tenant_id=$1 AND actor_id=$2 AND method=$3 AND route=$4 AND idempotency_key=$5 FOR UPDATE`,
		input.TenantID, input.ActorID, input.Method, input.Route, input.Key+"-cleanup-1").Scan(&lockID); err != nil {
		t.Fatalf("lock a cache entry during cleanup: %v", err)
	}
	for _, want := range []int64{1000, 1} {
		if deleted, err := store.DeleteExpiredCompleted(ctx); err != nil || deleted != want {
			t.Fatalf("clean expired cache while an entry is locked: deleted=%d want=%d err=%v", deleted, want, err)
		}
	}
	if err := locked.Commit(); err != nil {
		t.Fatal(err)
	}
	if deleted, err := store.DeleteExpiredCompleted(ctx); err != nil || deleted != 1 {
		t.Fatalf("clean previously locked entry: deleted=%d err=%v", deleted, err)
	}
	changed := recoverable
	changed.RequestHash = "changed"
	changed.StaleBefore = time.Now().Add(time.Minute)
	if _, _, err := store.Begin(ctx, changed); !errors.Is(err, idempotency.ErrKeyConflict) {
		t.Fatalf("cleanup discarded an expired recoverable fingerprint: %v", err)
	}
}

// 完成回执前同时抢占同一请求，须只有一个执行者；等待 goroutine 结束后才读取结果。
func assertConcurrentIdempotencyOwnership(t *testing.T, ctx context.Context, store *idempotency.PostgresStore, input idempotency.BeginInput) idempotency.Record {
	t.Helper()
	start := make(chan struct{})
	type beginResult struct {
		record idempotency.Record
		err    error
	}
	results := make(chan beginResult, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			record, execute, err := store.Begin(ctx, input)
			if err == nil && !execute {
				err = errors.New("unexpected replay before completion")
			}
			results <- beginResult{record: record, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	var owners, inProgress int
	var owner idempotency.Record
	for result := range results {
		switch {
		case result.err == nil:
			owners++
			owner = result.record
		case errors.Is(result.err, idempotency.ErrInProgress):
			inProgress++
		default:
			t.Fatalf("unexpected concurrent begin result: %v", result.err)
		}
	}
	if owners != 1 || inProgress != 1 {
		t.Fatalf("expected one owner and one in-progress result, got owners=%d in_progress=%d", owners, inProgress)
	}
	return owner
}

func TestOutboxLeaseRecoveryWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is not set; skipping PostgreSQL outbox workflow")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)

	var tenantID string
	if err := db.QueryRow(`SELECT id::text FROM tenant WHERE code='demo' LIMIT 1`).Scan(&tenantID); err != nil {
		t.Fatalf("lookup outbox test tenant: %v", err)
	}
	if _, err := db.Exec(`DELETE FROM event_outbox`); err != nil {
		t.Fatalf("clear isolated outbox: %v", err)
	}
	if _, err := db.Exec(`
INSERT INTO event_outbox(tenant_id,aggregate_type,aggregate_id,event_type,payload,max_attempts)
VALUES($1::uuid,'exam',gen_random_uuid(),'e2e.created','{}',3)`, tenantID); err != nil {
		t.Fatalf("seed outbox event: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	store := outbox.NewPostgresStore(db)
	claimed, err := store.Claim(ctx, "consumer-a", 10, time.Minute)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim outbox event: count=%d err=%v", len(claimed), err)
	}
	if _, err := db.Exec(`UPDATE event_outbox SET lock_expires_at=now()-interval '1 second' WHERE id=$1::uuid`, claimed[0].ID); err != nil {
		t.Fatalf("expire interrupted claim: %v", err)
	}
	reclaimed, err := store.Claim(ctx, "consumer-b", 10, time.Minute)
	if err != nil || len(reclaimed) != 1 || reclaimed[0].ID != claimed[0].ID {
		t.Fatalf("reclaim expired outbox lease: %#v err=%v", reclaimed, err)
	}
	if reclaimed[0].AttemptCount != 2 {
		t.Fatalf("reclaimed attempt count must advance, got %d", reclaimed[0].AttemptCount)
	}
	if err := store.MarkPublished(ctx, reclaimed[0].ID, "consumer-b"); err != nil {
		t.Fatalf("publish reclaimed event: %v", err)
	}
	remaining, err := store.Claim(ctx, "consumer-c", 10, time.Minute)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("published event must not be claimed again: %#v err=%v", remaining, err)
	}
}

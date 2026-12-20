package workerruntime

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestPostgresPruneSupersededWorkerAttemptsKeepsReplayAndSkipsLocks(t *testing.T) {
	admin := openClaimTestSchema(t)
	store := openAttemptRetentionStore(t, admin)
	ctx := t.Context()
	maintenance := db.WithTenantMaintenance(ctx)
	firstTenant, secondTenant := uuid.NewString(), uuid.NewString()
	execClaimTestSQL(t, admin, `
INSERT INTO tenant (id,tenant_id,name,code,status)
VALUES ($1,$1,'first','retention-first','active'), ($2,$2,'second','retention-second','active')`, firstTenant, secondTenant)
	result := map[string]any{"status": "original"}
	hash, err := ResultPayloadHash("v1", result)
	if err != nil {
		t.Fatal(err)
	}
	execClaimTestSQL(t, admin, `
INSERT INTO agent_worker_task (
  tenant_id, task_type, queue_name, source_type, source_id, status, payload_schema_version,
  idempotency_key, attempt_count, completed_at, lease_expires_at, lease_token,
  worker_service, worker_instance_id, result_schema_version, result_payload_hash, result
)
SELECT CASE WHEN name = 'second' THEN $2::uuid ELSE $1::uuid END,
       'ocr', 'retention-fixture', 'retention-fixture', gen_random_uuid(), status, 'v1', name, attempts,
       statement_timestamp() - finished_hours * interval '1 hour',
       statement_timestamp() + lease_hours * interval '1 hour',
       'completed-token', 'worker', 'instance', 'v1', $3, '{"status":"original"}'::jsonb
FROM (VALUES ('non-success','failed',2000,960,NULL::int), ('main','succeeded',6,760,-760),
             ('second','succeeded',2,760,-760), ('recent-parent','succeeded',2,719,NULL),
             ('future-lease','succeeded',2,760,1), ('missing-final','succeeded',2,760,NULL),
             ('active','running',2,NULL,1)) AS fixture(name,status,attempts,finished_hours,lease_hours)`, firstTenant, secondTenant, hash)
	execClaimTestSQL(t, admin, `
WITH attempts(name, sequence, status, finished_hours) AS (
  SELECT 'non-success', n, 'failed', 960 FROM generate_series(1,2000) AS n
  UNION ALL
  SELECT * FROM (VALUES
    ('main',1,'failed',900), ('main',2,'lease_expired',900), ('main',3,'failed',900),
    ('main',4,'failed',761), ('main',5,'cancelled',900), ('main',6,'succeeded',762),
    ('main',7,'failed',905), ('main',8,'failed',NULL::int), ('main',9,'failed',719),
    ('second',1,'failed',900), ('second',2,'succeeded',760),
    ('recent-parent',1,'failed',780), ('recent-parent',2,'succeeded',719),
    ('future-lease',1,'failed',780), ('future-lease',2,'succeeded',760),
    ('missing-final',1,'failed',780), ('active',1,'failed',850), ('active',2,'running',NULL)
  ) AS fixture(name,sequence,status,finished_hours)
)
INSERT INTO agent_worker_task_attempt (tenant_id,task_id,attempt_no,worker_service,worker_instance_id,lease_token,status,completed_at)
SELECT t.tenant_id,t.id,a.sequence,'worker','instance',
       CASE WHEN a.status='succeeded' THEN 'completed-token' ELSE 'old-token' END,
       a.status,CASE WHEN a.finished_hours = 760 THEN t.completed_at
                     ELSE statement_timestamp() - a.finished_hours * interval '1 hour' END
FROM attempts AS a JOIN agent_worker_task AS t ON t.idempotency_key=a.name`)

	var taskID, original string
	const snapshot = `
SELECT t.id::text, t.xmin::text || to_jsonb(t)::text || a.xmin::text || to_jsonb(a)::text
FROM agent_worker_task AS t JOIN agent_worker_task_attempt AS a
  ON a.tenant_id=t.tenant_id AND a.task_id=t.id AND a.attempt_no=t.attempt_count
WHERE t.idempotency_key='main'`
	if err := admin.QueryRowContext(ctx, snapshot).Scan(&taskID, &original); err != nil {
		t.Fatal(err)
	}
	for _, request := range []context.Context{ctx, db.WithTenant(ctx, firstTenant)} {
		if _, err := store.PruneSupersededAttempts(request, nil, 1); !errors.Is(err, errAttemptRetentionMaintenance) {
			t.Fatalf("unscoped or tenant-scoped retention was not denied: %v", err)
		}
		if _, err := store.PreviewSupersededAttempts(request, nil, 1); !errors.Is(err, errAttemptRetentionMaintenance) {
			t.Fatalf("unscoped or tenant-scoped preview was not denied: %v", err)
		}
	}
	if _, err := NewPostgresStore(admin).PruneSupersededAttempts(maintenance, nil, 1); !errors.Is(err, errAttemptRetentionMaintenance) {
		t.Fatalf("unrestricted login was not denied: %v", err)
	}
	if _, err := NewPostgresStore(admin).PreviewSupersededAttempts(maintenance, nil, 1); !errors.Is(err, errAttemptRetentionMaintenance) {
		t.Fatalf("unrestricted preview login was not denied: %v", err)
	}
	if _, err := store.PruneSupersededAttempts(maintenance, nil, 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty batch was not denied: %v", err)
	}
	locked, err := admin.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Rollback()
	// 同时锁父任务和一条旧尝试。清理应继续处理其他尝试，且重扫能找回被跳过的行。
	if _, err := locked.ExecContext(ctx, `SELECT id FROM agent_worker_task WHERE id=$1 FOR UPDATE`, taskID); err != nil {
		t.Fatal(err)
	}
	if _, err := locked.ExecContext(ctx, `SELECT id FROM agent_worker_task_attempt WHERE task_id=$1 AND attempt_no=1 FOR UPDATE`, taskID); err != nil {
		t.Fatal(err)
	}
	const attemptSnapshot = `SELECT md5(string_agg(a.xmin::text || to_jsonb(a)::text, '' ORDER BY a.id)) FROM agent_worker_task_attempt AS a`
	var attemptsBefore, attemptsAfter string
	if err := admin.QueryRowContext(ctx, attemptSnapshot).Scan(&attemptsBefore); err != nil {
		t.Fatal(err)
	}
	firstPreview, err := store.PreviewSupersededAttempts(maintenance, nil, math.MaxInt)
	if err != nil || firstPreview.Scanned != 2000 || firstPreview.Candidates != 0 || firstPreview.Next == nil {
		t.Fatalf("first preview returned the wrong scan page: %+v, %v", firstPreview, err)
	}
	// 预览能读取另一事务锁住的候选。紧接的删除仍应跳过它。
	lastPreview, err := store.PreviewSupersededAttempts(maintenance, firstPreview.Next, math.MaxInt)
	if err != nil || lastPreview.Scanned != 10 || lastPreview.Candidates != 4 || lastPreview.Next != nil {
		t.Fatalf("continuation did not report all eligible attempts: %+v, %v", lastPreview, err)
	}
	if err := admin.QueryRowContext(ctx, attemptSnapshot).Scan(&attemptsAfter); err != nil || attemptsAfter != attemptsBefore {
		t.Fatalf("preview modified worker attempts: %v", err)
	}
	var after string
	if err := admin.QueryRowContext(ctx, snapshot).Scan(&taskID, &after); err != nil || after != original {
		t.Fatalf("preview modified the parent or final attempt: %v", err)
	}
	prune := func(cursor *AttemptRetentionCursor, scanned, deleted int, hasNext bool) *AttemptRetentionCursor {
		t.Helper()
		page, err := store.PruneSupersededAttempts(maintenance, cursor, math.MaxInt)
		if err != nil || page.Scanned != scanned || page.Deleted != deleted || (page.Next != nil) != hasNext {
			t.Fatalf("prune result=%+v error=%v, wanted scanned=%d deleted=%d next=%t", page, err, scanned, deleted, hasNext)
		}
		return page.Next
	}
	// 运行与独立 Worker 相同的调度器。父任务和旧尝试锁跨过第一轮，释放后仅在下一轮补扫。
	start := time.Unix(3600, 0)
	ticks := make(chan time.Time, 5)
	for _, offset := range []time.Duration{0, 30 * time.Second, time.Hour, 6*time.Hour + 30*time.Second, 6*time.Hour + time.Minute} {
		ticks <- start.Add(offset)
	}
	close(ticks)
	var firstTail *AttemptRetentionCursor
	expected := []struct{ scanned, deleted int }{{2000, 0}, {10, 3}, {2000, 0}, {7, 1}}
	batchIndex := 0
	RunAttemptRetention(maintenance, ticks, store.PruneSupersededAttempts, func(batch AttemptRetentionBatch, err error) {
		if batchIndex >= len(expected) || err != nil {
			t.Fatalf("unexpected scheduled batch %d: %+v, %v", batchIndex, batch, err)
		}
		want := expected[batchIndex]
		if batch.Scanned != want.scanned || batch.Deleted != want.deleted {
			t.Fatalf("scheduled batch %d: %+v, want %+v", batchIndex, batch, want)
		}
		if batchIndex == 0 {
			firstTail = batch.Next
		}
		if batchIndex == 1 {
			if err := locked.Rollback(); err != nil {
				t.Fatal(err)
			}
		}
		batchIndex++
	})
	if batchIndex != len(expected) || firstTail == nil {
		t.Fatalf("scheduled %d batches, want %d; first page continuation %v", batchIndex, len(expected), firstTail)
	}
	prune(firstTail, 6, 0, false)

	if err := admin.QueryRowContext(ctx, snapshot).Scan(&taskID, &after); err != nil || after != original {
		t.Fatalf("parent or final attempt data/xmin changed: %v", err)
	}
	task, err := store.Get(maintenance, firstTenant, taskID)
	if err != nil {
		t.Fatal(err)
	}
	attempts := make([]int, 0, len(task.Attempts))
	for _, attempt := range task.Attempts {
		attempts = append(attempts, attempt.AttemptNo)
	}
	if !slices.Equal(attempts, []int{4, 5, 6, 7, 8, 9}) {
		t.Fatalf("unexpected retained attempts: %v", attempts)
	}
	if _, err := store.AuthorizeCompletedLease(maintenance, taskID, "old-token", "worker", "instance"); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("old lease was not rejected: %v", err)
	}
	if _, err := store.AuthorizeCompletedLease(maintenance, taskID, "completed-token", "worker", "instance"); err != nil {
		t.Fatalf("original completed lease was rejected: %v", err)
	}
	replayed, err := store.Complete(maintenance, firstTenant, taskID,
		CompleteInput{LeaseToken: "completed-token", ResultSchemaVersion: "v1", Result: result})
	if err != nil || replayed.ID != taskID || replayed.AttemptCount != 6 || replayed.Result["status"] != "original" {
		t.Fatalf("original completion did not replay: %+v, %v", replayed, err)
	}
	if _, err := store.Complete(maintenance, firstTenant, taskID, CompleteInput{
		LeaseToken: "completed-token", ResultSchemaVersion: "v1", Result: map[string]any{"status": "changed"},
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed completion fingerprint was not rejected: %v", err)
	}
}

func openAttemptRetentionStore(t *testing.T, admin *sql.DB) *PostgresStore {
	t.Helper()
	var schema string
	if err := admin.QueryRowContext(t.Context(), `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	schemaIdentifier := pgx.Identifier{schema}.Sanitize()
	execClaimTestSQL(t, admin, `GRANT USAGE ON SCHEMA `+schemaIdentifier+` TO edugrade_tenant_runtime`)
	execClaimTestSQL(t, admin, `GRANT SELECT ON tenant, agent_worker_task, agent_worker_task_attempt TO edugrade_tenant_runtime`)
	execClaimTestSQL(t, admin, `GRANT UPDATE ON agent_worker_task TO edugrade_tenant_runtime`)
	execClaimTestSQL(t, admin, `GRANT DELETE, UPDATE ON agent_worker_task_attempt TO edugrade_tenant_runtime`)
	login := "attempt_retention_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	role, password := pgx.Identifier{login}.Sanitize(), uuid.NewString()
	execClaimTestSQL(t, admin, `CREATE ROLE `+role+` LOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS PASSWORD '`+password+`'`)
	t.Cleanup(func() {
		if _, err := admin.Exec(`DROP ROLE ` + role); err != nil {
			t.Errorf("drop retention fixture role: %v", err)
		}
	})
	execClaimTestSQL(t, admin, `GRANT edugrade_tenant_runtime TO `+role)
	dsn, err := url.Parse(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if err != nil || dsn.Host == "" {
		t.Fatal("retention fixture requires an isolated PostgreSQL URL")
	}
	dsn.User = url.UserPassword(login, password)
	settings := dsn.Query()
	settings.Set("search_path", schema)
	dsn.RawQuery = settings.Encode()
	maintenance, closeDatabase, err := db.OpenMaintenancePostgres(config.PostgresConfig{
		DSN: dsn.String(), TenantRLSEnabled: true, MaxOpenConns: 1, MaxIdleConns: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeDatabase() })
	return NewPostgresStore(maintenance)
}

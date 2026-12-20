package workerruntime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

type claimStatementCounter struct{}

func (claimStatementCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if count, ok := ctx.Value(claimStatementCounter{}).(*int); ok {
		switch strings.TrimSpace(strings.ToLower(data.SQL)) {
		case "begin", "commit", "rollback":
		default:
			(*count)++
		}
	}
	return ctx
}

func (claimStatementCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPostgresClaimBatchesLeasesAndAttempts(t *testing.T) {
	database := openClaimTestSchema(t)
	active, second, inactive := uuid.NewString(), uuid.NewString(), uuid.NewString()
	execClaimTestSQL(t, database, `
INSERT INTO tenant (id, tenant_id, name, code, status)
VALUES ($1,$1,'first','claim-first','active'),
       ($2,$2,'second','claim-second','active'),
       ($3,$3,'disabled','claim-disabled','inactive')
`, active, second, inactive)
	for _, limit := range []int{2, 32} {
		t.Run(fmt.Sprintf("limit=%d", limit), func(t *testing.T) {
			testPostgresClaimBatch(t, database, active, second, inactive, limit)
		})
	}
	t.Run("receipt conflict rolls back entire claim", func(t *testing.T) {
		testPostgresClaimBatchRollback(t, database, active)
	})
}

func TestPostgresHeartbeatRequiresOpenAttempt(t *testing.T) {
	database := openClaimTestSchema(t)
	tenant := uuid.NewString()
	execClaimTestSQL(t, database, `
INSERT INTO tenant (id, tenant_id, name, code, status)
VALUES ($1,$1,'synthetic heartbeat','heartbeat-attempt','active')`, tenant)
	store := NewPostgresStore(database)
	for _, scenario := range []struct {
		name, damage string
		wantAttempts int
	}{
		{"missing", "DELETE FROM agent_worker_task_attempt WHERE task_id=$1", 0},
		{"closed", "UPDATE agent_worker_task_attempt SET status='failed',completed_at=clock_timestamp() WHERE task_id=$1", 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			id, queue := uuid.NewString(), "heartbeat-"+scenario.name
			seedClaimTask(t, database, tenant, queue, id, StatusQueued, 0, 0, 3, "ocr", "claim-test")
			claimed, err := store.Claim(ctx, tenant, ClaimInput{
				QueueName: queue, WorkerService: "claim-worker", WorkerInstanceID: "claim-instance", Limit: 1, LeaseSeconds: 60,
			})
			if err != nil || len(claimed) != 1 || claimed[0].ID != id || claimed[0].LeaseExpiresAt == nil {
				t.Fatalf("claim heartbeat fixture: %d tasks, err=%v", len(claimed), err)
			}

			// 正常领取创建尝试后，构造尝试缺失或终结的异常历史。当前任务租约仍有效，续租也必须整体回滚。
			execClaimTestSQL(t, database, scenario.damage, id)
			got, err := store.Heartbeat(ctx, tenant, id, HeartbeatInput{
				LeaseToken: claimed[0].LeaseToken, WorkerService: "claim-worker", WorkerInstanceID: "claim-instance", LeaseSeconds: 120,
			})
			if !errors.Is(err, ErrConflict) || got.ID != "" {
				t.Fatalf("heartbeat succeeded without an open attempt: task=%s err=%v", got.ID, err)
			}
			stored, err := store.Get(ctx, tenant, id)
			if err != nil || stored.Status != StatusLeased || stored.Revision != claimed[0].Revision ||
				stored.LeaseExpiresAt == nil || !stored.LeaseExpiresAt.Equal(*claimed[0].LeaseExpiresAt) {
				t.Fatalf("rejected heartbeat changed task status=%s revision=%d expiry=%v: %v", stored.Status, stored.Revision, stored.LeaseExpiresAt, err)
			}
			if len(stored.Attempts) != scenario.wantAttempts || (scenario.wantAttempts == 1 &&
				(stored.Attempts[0].Status != StatusFailed || stored.Attempts[0].CompletedAt == nil || stored.Attempts[0].HeartbeatAt != nil)) {
				t.Fatal("rejected heartbeat changed attempt history")
			}
			var state string
			if err := database.QueryRowContext(ctx, "SELECT metadata->>'state' FROM agent_worker_heartbeat WHERE tenant_id=$1 AND queue_name=$2",
				tenant, queue).Scan(&state); err != nil || state != "polling" {
				t.Fatalf("rejected heartbeat changed worker presence state=%q: %v", state, err)
			}
		})
	}
}

func openClaimTestSchema(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated PostgreSQL test DSN required")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !strings.HasSuffix(cfg.Database, "_test") {
		t.Fatal("isolated PostgreSQL test database required")
	}
	admin := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = admin.Close() })
	schema := pgx.Identifier{"claim_batch_" + strings.ReplaceAll(uuid.NewString(), "-", "")}.Sanitize()
	execClaimTestSQL(t, admin, "CREATE SCHEMA "+schema)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg.RuntimeParams["search_path"] = schema + ",public"
	cfg.Tracer = claimStatementCounter{}
	database := stdlib.OpenDB(*cfg)
	database.SetMaxOpenConns(2)
	t.Cleanup(func() { _ = database.Close() })
	for _, table := range []string{"tenant", "agent_worker_task", "agent_worker_task_attempt", "agent_worker_heartbeat"} {
		execClaimTestSQL(t, database, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)")
	}
	// LIKE 保留唯一约束但不复制外键。恢复尝试到任务的约束，覆盖同一语句内更新任务并插入回执。
	execClaimTestSQL(t, database, `
ALTER TABLE agent_worker_task_attempt ADD FOREIGN KEY (tenant_id, task_id)
REFERENCES agent_worker_task (tenant_id, id)
`)
	return database
}

func testPostgresClaimBatch(t *testing.T, database *sql.DB, active, second, inactive string, limit int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	queue := fmt.Sprintf("claim-%d", limit)
	// 用相同优先级和时间戳覆盖 ID 排序。过期任务和待领取任务均跨两个启用租户。
	first := fmt.Sprintf("10000000-0000-%04d-0000-000000000001", limit)
	tie := fmt.Sprintf("10000000-0000-%04d-0000-000000000002", limit)
	groups := []string{tie, first}
	for i := 2; i < limit; i++ {
		groups = append(groups, uuid.NewString())
	}
	exhausted := make([]string, 0, limit)
	for i, id := range groups[:limit] {
		tenant, status, attempts := active, StatusQueued, 0
		if i%2 == 1 {
			tenant, status, attempts = second, StatusRunning, 1
		}
		seedClaimTask(t, database, tenant, queue, id, status, i/2, attempts, 3, "ocr", "claim-test")
		exhaustedID := uuid.NewString()
		seedClaimTask(t, database, tenant, queue, exhaustedID, status, i/2, 2, 1, "ocr", "claim-test")
		exhausted = append(exhausted, exhaustedID)
	}
	if limit > 2 {
		execClaimTestSQL(t, database, "UPDATE agent_worker_task SET created_at='2000-01-02' WHERE id=$1", groups[2])
	}
	disabled, source, locked := uuid.NewString(), uuid.NewString(), uuid.NewString()
	seedClaimTask(t, database, inactive, queue, disabled, StatusQueued, -1, 0, 3, "ocr", "claim-test")
	seedClaimTask(t, database, active, queue, source, StatusRunning, -1, 2, 1, "ai_grade", "subjective_grading_run")
	seedClaimTask(t, database, active, queue, locked, StatusQueued, -1, 0, 3, "ocr", "claim-test")
	lock, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	// 保持取消操作的任务锁直到领取提交，让领取跳过正在被取消的最高优先级任务。
	if _, err := lock.ExecContext(ctx, "UPDATE agent_worker_task SET status='cancelled' WHERE id=$1", locked); err != nil {
		t.Fatal(err)
	}
	statementCount := 0
	store := NewPostgresStore(database)
	claimed, err := store.ClaimAcrossTenants(context.WithValue(ctx, claimStatementCounter{}, &statementCount), active, ClaimInput{
		QueueName: queue, WorkerService: "claim-worker", WorkerInstanceID: "claim-instance", Limit: limit, LeaseSeconds: 60,
	})
	if err != nil || len(claimed) != limit || statementCount != 8 {
		t.Fatalf("claim(%d) returned %d tasks using %d statements: %v", limit, len(claimed), statementCount, err)
	}
	t.Logf("claimed %d tasks, settled %d exhausted tasks using %d SQL statements", limit, len(exhausted), statementCount)
	if err := lock.Commit(); err != nil {
		t.Fatal(err)
	}
	gotIDs := make([]string, 0, limit)
	tokens := make(map[string]bool, limit)
	for _, task := range claimed {
		gotIDs = append(gotIDs, task.ID)
		if task.Status != StatusLeased || task.Revision != 2 || task.LeaseToken == "" || tokens[task.LeaseToken] ||
			task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.Equal(task.UpdatedAt.Add(time.Minute)) {
			t.Fatalf("invalid task lease: %+v", task)
		}
		tokens[task.LeaseToken] = true
		checkClaimAttempts(t, ctx, store, task)
	}
	for start := 0; start < limit; start += 2 {
		if start == 2 {
			groups[start], groups[start+1] = groups[start+1], groups[start]
			continue
		}
		slices.Sort(groups[start : start+2])
	}
	if !slices.Equal(gotIDs, groups[:limit]) {
		t.Fatalf("claim order: got %v, want %v", gotIDs, groups[:limit])
	}
	for i, id := range exhausted {
		tenant, code := active, exhaustionReason
		if i%2 == 1 {
			tenant, code = second, "lease_expired"
		}
		finished, err := store.Get(ctx, tenant, id)
		if err != nil || finished.Status != StatusDeadLetter || finished.ErrorCode != code ||
			finished.ErrorDetail["reason"] != exhaustionReason || finished.MaxAttempts != 2 || finished.LeaseToken != "" {
			t.Fatalf("exhausted task: %+v, %v", finished, err)
		}
		if code == "lease_expired" && (len(finished.Attempts) != 1 || finished.Attempts[0].Status != "lease_expired" ||
			finished.Attempts[0].ErrorDetail["reason"] != exhaustionReason) {
			t.Fatalf("exhausted attempt: %+v", finished.Attempts)
		}
	}
	for _, excluded := range []struct{ tenant, id, status string }{
		{inactive, disabled, StatusQueued}, {active, source, StatusRunning}, {active, locked, StatusCancelled},
	} {
		task, err := store.Get(ctx, excluded.tenant, excluded.id)
		if err != nil || task.Status != excluded.status {
			t.Fatalf("excluded %s changed to %s: %v", excluded.id, task.Status, err)
		}
	}
}

func checkClaimAttempts(t *testing.T, ctx context.Context, store *PostgresStore, task Task) {
	t.Helper()
	attempts, err := store.listAttempts(ctx, task.TenantID, task.ID)
	if err != nil || len(attempts) != task.AttemptCount || len(attempts) == 0 {
		t.Fatalf("task %s attempts: %+v, %v", task.ID, attempts, err)
	}
	current := attempts[len(attempts)-1]
	if current.TenantID != task.TenantID || current.LeaseToken != task.LeaseToken || current.Status != StatusLeased || current.WorkerInstanceID != task.WorkerInstanceID ||
		current.WorkerService != task.WorkerService || !current.StartedAt.Equal(task.UpdatedAt) || current.CompletedAt != nil {
		t.Fatalf("receipt does not match task lease: %+v, %+v", current, task)
	}
	if len(attempts) == 2 {
		previous := attempts[0]
		if previous.Status != "lease_expired" || previous.ErrorCode != "lease_expired" ||
			previous.CompletedAt == nil || !previous.CompletedAt.Equal(current.StartedAt) || previous.ErrorDetail["legacy"] != true {
			t.Fatalf("prior attempt was not settled before re-lease: %+v", previous)
		}
	}
}

func testPostgresClaimBatchRollback(t *testing.T, database *sql.DB, tenant string) {
	t.Helper()
	ctx := t.Context()
	const queue = "claim-rollback"
	valid, conflict, exhausted := uuid.NewString(), uuid.NewString(), uuid.NewString()
	seedClaimTask(t, database, tenant, queue, valid, StatusRunning, 0, 1, 3, "ocr", "claim-test")
	seedClaimTask(t, database, tenant, queue, conflict, StatusQueued, 1, 0, 3, "ocr", "claim-test")
	seedClaimTask(t, database, tenant, queue, exhausted, StatusQueued, 0, 2, 1, "ocr", "claim-test")
	// 制造与下一次尝试序号冲突的旧行，让回执失败发生在任务已更新之后。
	execClaimTestSQL(t, database, `
INSERT INTO agent_worker_task_attempt (tenant_id, task_id, attempt_no, worker_service, worker_instance_id, lease_token, status)
VALUES ($1,$2,1,'old-worker','old-instance','old-token','failed')
`, tenant, conflict)
	store := NewPostgresStore(database)
	tasks, err := store.Claim(ctx, tenant, ClaimInput{QueueName: queue, WorkerService: "claim-worker", WorkerInstanceID: "rollback", Limit: 2})
	var pgErr *pgconn.PgError
	if tasks != nil || !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("wanted duplicate receipt failure: %v, %v", tasks, err)
	}
	task, err := store.Get(ctx, tenant, valid)
	if err != nil || task.Status != StatusRunning || task.AttemptCount != 1 || task.Revision != 1 ||
		len(task.Attempts) != 1 || task.Attempts[0].CompletedAt != nil {
		t.Fatalf("old lease did not survive rollback: %+v, %v", task, err)
	}
	for _, id := range []string{conflict, exhausted} {
		task, err := store.Get(ctx, tenant, id)
		if err != nil || task.Status != StatusQueued || task.Revision != 1 {
			t.Fatalf("partial task update after rollback: %+v, %v", task, err)
		}
	}
	var heartbeatCount int
	if err := database.QueryRowContext(ctx, "SELECT count(*) FROM agent_worker_heartbeat WHERE queue_name=$1", queue).Scan(&heartbeatCount); err != nil || heartbeatCount != 0 {
		t.Fatalf("partial heartbeat after rollback: %d, %v", heartbeatCount, err)
	}
}

func seedClaimTask(t *testing.T, database *sql.DB, tenant, queue, id, status string, priority, attempts, maxAttempts int, taskType, sourceType string) {
	t.Helper()
	execClaimTestSQL(t, database, `
WITH seeded AS (
  INSERT INTO agent_worker_task (id, tenant_id, task_type, queue_name, source_type, source_id, status,
    priority, payload_schema_version, idempotency_key, max_attempts, attempt_count, lease_token, lease_expires_at, created_at)
  VALUES ($1,$2,$3,$4,$5,gen_random_uuid(),$6,$7,'test',gen_random_uuid()::text,$8,$9,
    CASE WHEN $6='running' THEN 'old-token' END, '2000-01-01', '2000-01-01')
  RETURNING id, tenant_id, lease_token, status, attempt_count
)
INSERT INTO agent_worker_task_attempt (tenant_id, task_id, attempt_no, worker_service, worker_instance_id, lease_token, status, error_detail)
SELECT tenant_id,id,attempt_count,'old-worker','old-instance',lease_token,status,'{"legacy":true}'::jsonb
FROM seeded WHERE status='running'
`, id, tenant, taskType, queue, sourceType, status, priority, maxAttempts, attempts)
}

func execClaimTestSQL(t *testing.T, database *sql.DB, query string, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := database.ExecContext(ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}

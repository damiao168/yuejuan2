package workerruntime

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestOperationalWorkerMetricsUsesReadyTasksAndActiveTenants(t *testing.T) {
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
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	schema := "queue_metrics_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := admin.ExecContext(cleanupCtx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg.RuntimeParams["search_path"] = schema + ",public"
	database := stdlib.OpenDB(*cfg)
	database.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = database.Close() })
	for _, table := range []string{"tenant", "agent_worker_task", "agent_worker_task_attempt", "agent_worker_heartbeat"} {
		if _, err := database.ExecContext(ctx, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)"); err != nil {
			t.Fatal(err)
		}
	}
	active, suspended, deleted := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := database.ExecContext(ctx, `
INSERT INTO tenant(id,tenant_id,name,code,status,deleted_at)
VALUES ($1,$1,'metrics active','metrics-active','active',NULL),
       ($2,$2,'metrics disabled','metrics-disabled','inactive',NULL),
       ($3,$3,'metrics deleted','metrics-deleted','active',now())`, active, suspended, deleted); err != nil {
		t.Fatal(err)
	}
	// 已安排将来重试的任务计入 queued 深度，但不能把它们算为已滞留的任务。
	// 同一个实例的重复 stale 任务只计一次，已停用或删除的学校全部排除。
	if _, err := database.ExecContext(ctx, `
INSERT INTO agent_worker_task(tenant_id,task_type,queue_name,source_type,source_id,status,payload_schema_version,
                              idempotency_key,worker_service,worker_instance_id,created_at,not_before,updated_at)
SELECT tenant_id, 'ocr', queue, 'metrics_test', gen_random_uuid(), status, 'test',
       gen_random_uuid()::text, service, instance, now() - created_age, now() + ready_delay, now() - update_age
FROM (VALUES
  ($1::uuid,'ocr','queued',NULL,NULL,'6 hours'::interval,'-8 minutes'::interval,'1 minute'::interval),
  ($1,'ocr','queued',NULL,NULL,'1 day','4 hours','1 minute'),
  ($1,'ocr','leased','ocr-worker','stale-worker','6 minutes',NULL,'4 minutes'),
  ($1,'ocr','running','ocr-worker','stale-worker','6 minutes',NULL,'4 minutes'),
  ($1,'ocr','running','ocr-worker','live-worker','6 minutes',NULL,'5 seconds'),
  ($1,'ocr','dead_letter','ocr-worker','finished-worker','1 day',NULL,'1 day'),
  ($1,'sensitive-custom-queue','leased','sensitive-custom-service','custom-worker','1 hour',NULL,'3 minutes'),
  ($1,'ocr','succeeded','ocr-worker','finished-worker','1 day',NULL,'1 day'),
  ($2,'ocr','leased','ocr-worker','suspended-worker','1 day',NULL,'1 day'),
  ($3,'ocr','queued',NULL,NULL,'1 day',NULL,'1 day')
) AS cases(tenant_id, queue, status, service, instance, created_age, ready_delay, update_age)`, active, suspended, deleted); err != nil {
		t.Fatal(err)
	}
	sample, err := NewPostgresStore(database).ReadOperationalMetrics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	depths := map[string]OperationalQueueMetrics{}
	for _, value := range sample.Queues {
		depths[value.Queue] = value
	}
	got := depths["ocr"]
	if got.Queued != 2 || got.Leased != 1 || got.Running != 2 || got.DeadLetter != 1 ||
		got.OldestReadyAge < 480 || got.OldestReadyAge >= 3600 {
		t.Fatalf("OCR queue sample: %+v", got)
	}
	if depths["other"].Leased != 1 || depths["subjective-grading"].Queue == "" ||
		depths["subjective-grading"].OldestReadyAge != 0 || depths["sensitive-custom-queue"].Queue != "" {
		t.Fatalf("unexpected queue labels or values: %+v", depths)
	}
	heartbeats := map[string]int64{}
	for _, value := range sample.Heartbeats {
		heartbeats[value.Service] = value.Stale
	}
	_, emittedPrivateLabel := heartbeats["sensitive-custom-service"]
	if heartbeats["ocr-worker"] != 1 || heartbeats["other"] != 1 || emittedPrivateLabel {
		t.Fatalf("unexpected heartbeat labels or values: %+v", heartbeats)
	}
	t.Run("scoped live dashboard aggregates retries once per queue", func(t *testing.T) {
		testScopedQueueRetryMetrics(t, ctx, database, active, suspended)
	})
}

func testScopedQueueRetryMetrics(t *testing.T, ctx context.Context, database *sql.DB, active, suspended string) {
	t.Helper()
	// 同一任务有多个尝试，按尝试时间和自身序号计入重试，但任务计数只增加一次。
	otherActive := uuid.NewString()
	if _, err := database.ExecContext(ctx, `
INSERT INTO tenant(id,tenant_id,name,code,status) VALUES ($1,$1,'metrics second active','metrics-active-2','active')`, otherActive); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO agent_worker_task (tenant_id, task_type, queue_name, source_type, source_id,
                               status, payload_schema_version, idempotency_key, worker_instance_id)
VALUES ($1,'ocr','ocr','metrics_test',gen_random_uuid(),'failed','test','extra-tenant-task','extra-tenant-worker')`, otherActive); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO agent_worker_task_attempt
       (tenant_id,task_id,attempt_no,worker_service,worker_instance_id,lease_token,status,completed_at)
SELECT t.tenant_id,t.id,a.n,'ocr-worker',t.worker_instance_id,'test-lease',a.status,now()-a.age
FROM (VALUES
  ('stale-worker','leased',1,'failed','10 minutes'::interval),
  ('stale-worker','leased',2,'failed','20 minutes'),
  ('stale-worker','leased',3,'failed','20 minutes'),
  ('stale-worker','running',1,'failed','2 hours'),
  ('stale-worker','running',2,'succeeded','22 minutes'),
  ('extra-tenant-worker','failed',1,'failed','12 minutes'),
  ('suspended-worker','leased',1,'failed','30 minutes')
) a(instance,task_status,n,status,age)
JOIN agent_worker_task t ON t.worker_instance_id=a.instance AND t.status=a.task_status
WHERE t.tenant_id IN ($1,$2,$3)`, active, otherActive, suspended); err != nil {
		t.Fatal(err)
	}
	store := NewPostgresStore(database)
	tenantMetrics, err := store.Metrics(ctx, active)
	if err != nil {
		t.Fatal(err)
	}
	platformMetrics, err := store.MetricsAcrossTenants(ctx, active)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		metrics         Metrics
		retries, failed int
	}{
		{tenantMetrics, 2, 0},
		{platformMetrics, 3, 1},
	} {
		queues := tc.metrics.Queues
		if len(queues) != 2 || queues[0].QueueName != "ocr" || queues[1].QueueName != "sensitive-custom-queue" ||
			queues[0].Leased != 1 || queues[0].Running != 2 || queues[0].RetryLastHour != tc.retries ||
			queues[0].Failed != tc.failed || queues[1].RetryLastHour != 0 {
			t.Fatalf("retry aggregation or tenant isolation: %+v", queues)
		}
	}
}

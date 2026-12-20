package paper

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
)

type rubricDraftReplicaTestStore struct {
	rubricDraftJobStore
	replicas []rubricDraftJobStore
	next     atomic.Uint32
}

func (s *rubricDraftReplicaTestStore) claimRubricDraftJob(ctx context.Context, lease time.Duration, id string) (*rubricDraftJobRecord, error) {
	return s.replicas[int(s.next.Add(1))%len(s.replicas)].claimRubricDraftJob(ctx, lease, id)
}

// 正式迁移在唯一 schema 中执行，再切换到无 BYPASSRLS 权限的临时角色。
// 两个独立连接池共同领取不同租户的任务，验证数据库共享锁，而不是进程内互斥。
func TestRubricDraftJobsPostgresReplicasShareFiveSlotsWithRLS(t *testing.T) {
	left, right, prepare := newRubricDraftPostgresFixture(t)
	store := &rubricDraftReplicaTestStore{rubricDraftJobStore: left, replicas: []rubricDraftJobStore{left, right}}
	assertRubricDraftJobConcurrency(t, store, prepare)
}

func TestRubricDraftJobsPostgresLeaseExpiryDoesNotReplayAndRejectsLateResults(t *testing.T) {
	left, right, prepare := newRubricDraftPostgresFixture(t)
	for _, cancelling := range []bool{false, true} {
		record := rubricDraftJobFixture()
		prepare(record)
		seedRubricDraftJob(t, left, record)
		claimed, err := right.claimRubricDraftJob(t.Context(), time.Minute, record.Job.ID)
		if err != nil || claimed == nil {
			t.Fatalf("claim fixture: %#v err=%v", claimed, err)
		}
		if cancelling {
			if _, err = left.cancelRubricDraftJob(t.Context(), record.TenantID, record.ActorID, record.Job.ExamID, record.Job.ID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err = left.db.ExecContext(t.Context(), `
WITH source AS (
 UPDATE question_rubric_draft_job SET lease_until=clock_timestamp()-interval '1 second'
 WHERE id=$1 RETURNING tenant_id,id,lease_until
)
UPDATE agent_worker_task task SET lease_expires_at=source.lease_until
FROM source WHERE task.tenant_id=source.tenant_id AND task.task_type='rubric_draft' AND task.source_id=source.id`, record.Job.ID); err != nil {
			t.Fatal(err)
		}
		if err = left.finishRubricDraftJob(t.Context(), *claimed, "succeeded", &MathRubricDraftResponse{}, "", time.Time{}); !errors.Is(err, ErrConflict) {
			t.Fatalf("expired executor published before cleanup: %v", err)
		}
		if next, err := right.claimRubricDraftJob(t.Context(), time.Minute, record.Job.ID); err != nil || next != nil {
			t.Fatalf("expired upstream call was replayed: %#v err=%v", next, err)
		}
		current, err := left.getRubricDraftJob(t.Context(), record.TenantID, record.ActorID, record.Job.ExamID, record.Job.ID)
		want := "failed"
		if cancelling {
			want = "cancelled"
		}
		if err != nil || current.Job.Status != want || current.Job.Result != nil || current.Job.Attempt != 1 || current.LeaseToken != "" || !current.LeaseUntil.IsZero() {
			t.Fatalf("interrupted call retained live lease/result: %#v err=%v", current, err)
		}
		if current.Job.Error == "" && !cancelling {
			t.Fatal("failure recovery lost the warning about possible upstream charges")
		}
		if err = right.finishRubricDraftJob(t.Context(), *claimed, "succeeded", &MathRubricDraftResponse{}, "", time.Time{}); !errors.Is(err, ErrConflict) {
			t.Fatalf("late executor overwrote recovered status: %v", err)
		}
	}
}

func TestRubricDraftJobsPostgresConcurrentDuplicateClicksCreateOneRound(t *testing.T) {
	left, right, prepare := newRubricDraftPostgresFixture(t)
	record := rubricDraftJobFixture()
	prepare(record)
	results := make(chan RubricDraftJob, 20)
	failures := make(chan error, 20)
	var workers sync.WaitGroup
	for i := 0; i < 20; i++ {
		store := left
		if i%2 != 0 {
			store = right
		}
		next := record
		next.Job.ID, next.Job.RequestID = uuid.NewString(), uuid.NewString()
		workers.Add(1)
		go func(store *PostgresStore, next rubricDraftJobRecord) {
			defer workers.Done()
			job, err := store.createRubricDraftJob(t.Context(), next, false)
			if err != nil {
				failures <- err
			} else {
				results <- job
			}
		}(store, next)
	}
	workers.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Errorf("concurrent duplicate creation: %v", err)
	}
	ids := map[string]bool{}
	for job := range results {
		ids[job.ID] = true
		if job.Status != "queued" || job.Attempt != 0 {
			t.Fatalf("creation executed a model call: %#v", job)
		}
	}
	var count int
	if err := left.db.QueryRowContext(t.Context(), `SELECT count(*) FROM question_rubric_draft_job`).Scan(&count); err != nil || len(ids) != 1 || count != 1 {
		t.Fatalf("cross-replica duplicate clicks created ids=%d rows=%d err=%v", len(ids), count, err)
	}
}

func TestRubricDraftJobsPostgresSkipsBusyExamAndPreservesDedicatedLease(t *testing.T) {
	left, right, prepare := newRubricDraftPostgresFixture(t)
	first, second := rubricDraftJobFixture(), rubricDraftJobFixture()
	first.Job.CreatedAt = second.Job.CreatedAt.Add(-time.Second)
	for _, job := range []rubricDraftJobRecord{first, second} {
		prepare(job)
		seedRubricDraftJob(t, left, job)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tx, err := left.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, _, err := lockRubricDraftExamTx(ctx, tx, first.TenantID, first.Job.ExamID); err != nil {
		t.Fatal(err)
	}
	claimed, err := right.claimRubricDraftJob(ctx, time.Minute, "")
	if err != nil || claimed == nil || claimed.Job.ID != second.Job.ID {
		t.Fatalf("busy first exam blocked another exam: %#v %v", claimed, err)
	}
	runtime := workerruntime.NewPostgresStore(right.db)
	task, err := runtime.GetBySource(ctx, second.TenantID, workerruntime.RubricDraftSourceType, second.Job.ID)
	if err != nil || task.Status != workerruntime.StatusLeased || task.LeaseToken != claimed.LeaseToken ||
		task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.Equal(claimed.LeaseUntil) || task.AttemptCount != 1 {
		t.Fatalf("domain lease differs from the canonical lease: %#v %v", task, err)
	}
	if _, err := runtime.Cancel(ctx, task.TenantID, task.ID); !errors.Is(err, workerruntime.ErrSourceActivation) {
		t.Fatalf("a generic cancellation bypassed the dedicated lease: %v", err)
	}
	if _, err := runtime.AuthorizeLease(ctx, task.ID, task.LeaseToken, task.WorkerService, task.WorkerInstanceID); !errors.Is(err, workerruntime.ErrLeaseMismatch) {
		t.Fatalf("a generic worker capability claimed a paid rubric lease: %v", err)
	}
	if err := right.finishRubricDraftJob(ctx, *claimed, "succeeded", &MathRubricDraftResponse{}, "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	task, err = runtime.Get(ctx, task.TenantID, task.ID)
	if err != nil || task.Status != workerruntime.StatusSucceeded || len(task.Attempts) != 1 ||
		task.Attempts[0].CompletedAt == nil || task.Attempts[0].Status != workerruntime.StatusSucceeded ||
		len(task.Result) != 1 || task.Result["stored_in_source"] != true {
		t.Fatalf("canonical receipt did not settle with the domain result: %#v %v", task, err)
	}
}

func TestRubricDraftJobsPostgresSettlesLegacySlotAcrossReplicas(t *testing.T) {
	left, right, prepare := newRubricDraftPostgresFixture(t)
	first, second, remote := rubricDraftJobFixture(), rubricDraftJobFixture(), rubricDraftJobFixture()
	first.Local, second.Local = true, true
	for _, job := range []rubricDraftJobRecord{first, second, remote} {
		prepare(job)
		seedRubricDraftJob(t, left, job)
	}
	record, err := left.claimRubricDraftJob(t.Context(), time.Minute, first.Job.ID)
	if err != nil || record == nil {
		t.Fatalf("claim local: %#v %v", record, err)
	}
	if blocked, err := right.claimRubricDraftJob(t.Context(), time.Minute, second.Job.ID); err != nil || blocked != nil {
		t.Fatalf("another replica got a second local lease: %#v %v", blocked, err)
	}
	if allowed, err := right.claimRubricDraftJob(t.Context(), time.Minute, remote.Job.ID); err != nil || allowed == nil {
		t.Fatalf("local lease blocked an available remote slot: %#v %v", allowed, err)
	}
	if err := left.finishRubricDraftJob(t.Context(), *record, "failed", nil, "model unavailable", time.Time{}); err != nil {
		t.Fatal(err)
	}
	next, err := right.claimRubricDraftJob(t.Context(), time.Minute, second.Job.ID)
	if err != nil || next == nil {
		t.Fatalf("failed local inference did not free the local slot: %#v %v", next, err)
	}
	if _, err := left.cancelRubricDraftJob(t.Context(), next.TenantID, next.ActorID, next.Job.ExamID, next.Job.ID); err != nil {
		t.Fatal(err)
	}
	// 模拟旧执行者取消时同时返回限流。延迟的重试结算不能恢复任务或占住执行槽。
	if err := right.finishRubricDraftJob(t.Context(), *next, "queued", nil, "retry", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	task, err := workerruntime.NewPostgresStore(right.db).GetBySource(t.Context(), second.TenantID, workerruntime.RubricDraftSourceType, second.Job.ID)
	if err != nil || task.Status != workerruntime.StatusCancelled || task.NotBefore != nil || task.LeaseToken != "" {
		t.Fatalf("cancelled inference retained retry or lease: %#v %v", task, err)
	}
}

func TestRubricDraftJobsPostgresAppliesTeacherQueueLimitAcrossExams(t *testing.T) {
	left, right, prepare := newRubricDraftPostgresFixture(t)
	owner := rubricDraftJobFixture()
	const total = rubricDraftQueueLimit + 2
	start, results := make(chan struct{}), make(chan error, total)
	for i := range total {
		record := rubricDraftJobFixture()
		record.TenantID, record.ActorID, record.Scope = owner.TenantID, owner.ActorID, owner.Scope
		record.Job.Input.ExpectedQuestion.TenantID = owner.TenantID
		prepare(record)
		store := left
		if i%2 == 1 {
			store = right
		}
		go func() {
			<-start
			_, err := store.createRubricDraftJob(t.Context(), record, false)
			results <- err
		}()
	}
	close(start)
	var rejected int
	for range total {
		err := <-results
		if errors.Is(err, ErrRubricDraftQueueFull) {
			rejected++
		} else if err != nil {
			t.Errorf("create in distinct exam: %v", err)
		}
	}
	var sources, tasks int
	err := left.db.QueryRowContext(t.Context(), `SELECT
(SELECT count(*) FROM question_rubric_draft_job WHERE tenant_id=$1 AND actor_id=$2 AND status='queued'),
(SELECT count(*) FROM agent_worker_task WHERE tenant_id=$1 AND created_by=$2 AND task_type='rubric_draft' AND status='queued')`,
		owner.TenantID, owner.ActorID).Scan(&sources, &tasks)
	if err != nil || rejected != 2 || sources != rubricDraftQueueLimit || tasks != sources {
		t.Fatalf("cross-exam teacher quota or queue binding failed: rejected=%d sources=%d tasks=%d err=%v", rejected, sources, tasks, err)
	}
}

func newRubricDraftPostgresFixture(t *testing.T) (*PostgresStore, *PostgresStore, func(rubricDraftJobRecord)) {
	t.Helper()
	dsn := os.Getenv("YUEJUAN_RUBRIC_JOBS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("YUEJUAN_RUBRIC_JOBS_TEST_DATABASE_URL is not configured")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	suffix := time.Now().UnixNano()
	schema, role := fmt.Sprintf("review_rubric_jobs_%d", suffix), fmt.Sprintf("review_rubric_role_%d", suffix)
	if _, err = admin.ExecContext(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := admin.ExecContext(cleanupCtx, `DROP SCHEMA `+schema+` CASCADE`); err != nil {
			t.Errorf("remove rubric fixture schema: %v", err)
		}
		if _, err := admin.ExecContext(cleanupCtx, `DROP ROLE IF EXISTS `+role); err != nil {
			t.Errorf("remove rubric fixture role: %v", err)
		}
	})
	parsed, err := url.Parse(dsn)
	if err != nil || parsed.Scheme == "" {
		t.Fatal("test database requires a PostgreSQL URL")
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	setup, err := sql.Open("pgx", parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = setup.Close() })
	for _, ddl := range []string{
		`CREATE TABLE tenant (id uuid PRIMARY KEY,status text NOT NULL DEFAULT 'active',deleted_at timestamptz)`,
		`CREATE TABLE app_user (id uuid PRIMARY KEY,tenant_id uuid NOT NULL)`,
		`CREATE TABLE exam_session (id uuid PRIMARY KEY,tenant_id uuid,status text NOT NULL DEFAULT 'draft',archived_at timestamptz)`,
		`CREATE TABLE exam (id uuid PRIMARY KEY,tenant_id uuid,exam_session_id uuid,status text NOT NULL DEFAULT 'draft',archived_at timestamptz,deleted_at timestamptz)`,
		`CREATE TABLE question (id uuid PRIMARY KEY)`,
		`CREATE TABLE agent_worker_task (LIKE public.agent_worker_task INCLUDING ALL)`,
		`CREATE TABLE agent_worker_task_attempt (LIKE public.agent_worker_task_attempt INCLUDING ALL)`,
		`CREATE FUNCTION edugrade_tenant_matches(candidate uuid) RETURNS boolean LANGUAGE sql STABLE AS $$ SELECT current_setting('edugrade.tenant_id',true) IN ('maintenance',candidate::text) $$`,
	} {
		if _, err = setup.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	applyRubricFixtureMigration(t, ctx, setup, "000189_question_rubric_draft_jobs.sql")
	applyRubricFixtureMigration(t, ctx, setup, "000250_rubric_draft_worker_runtime.sql")
	for _, table := range []string{"agent_worker_task", "agent_worker_task_attempt"} {
		if _, err := setup.ExecContext(ctx, `ALTER TABLE `+table+` ENABLE ROW LEVEL SECURITY;
ALTER TABLE `+table+` FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON `+table+`
USING (edugrade_tenant_matches(tenant_id)) WITH CHECK (edugrade_tenant_matches(tenant_id));`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = admin.ExecContext(ctx, `CREATE ROLE `+role+` NOLOGIN NOSUPERUSER NOBYPASSRLS`); err != nil {
		t.Fatal(err)
	}
	for _, ddl := range []string{
		`GRANT USAGE ON SCHEMA ` + schema + ` TO ` + role,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA ` + schema + ` TO ` + role,
	} {
		if _, err = admin.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	// 这里只验证正式表的 RLS 与领取事务。应用按 context 绑定租户的连接包装器另有独立测试。
	query.Set("role", role)
	query.Set("edugrade.tenant_id", "maintenance")
	parsed.RawQuery = query.Encode()
	openReplica := func() *PostgresStore {
		database, err := sql.Open("pgx", parsed.String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = database.Close() })
		database.SetMaxOpenConns(10)
		var current string
		var superuser, bypass bool
		if err = database.QueryRowContext(ctx, `SELECT current_user,rolsuper,rolbypassrls FROM pg_roles WHERE rolname=current_user`).Scan(&current, &superuser, &bypass); err != nil || current != role || superuser || bypass {
			t.Fatalf("fixture did not enable real RLS identity: user=%s superuser=%t bypass=%t err=%v", current, superuser, bypass, err)
		}
		return NewPostgresStore(database)
	}
	prepare := func(record rubricDraftJobRecord) {
		t.Helper()
		for _, item := range []struct{ table, id string }{{"tenant", record.TenantID}, {"exam", record.Job.ExamID}, {"question", record.Job.QuestionID}} {
			statement, args := `INSERT INTO `+item.table+`(id) VALUES($1) ON CONFLICT DO NOTHING`, []any{item.id}
			if item.table == "exam" {
				statement, args = `INSERT INTO exam(id,tenant_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, []any{item.id, record.TenantID}
			}
			if _, err := setup.ExecContext(t.Context(), statement, args...); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := setup.ExecContext(t.Context(), `INSERT INTO app_user(id,tenant_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, record.ActorID, record.TenantID); err != nil {
			t.Fatal(err)
		}
	}
	return openReplica(), openReplica(), prepare
}

func applyRubricFixtureMigration(t *testing.T, ctx context.Context, db *sql.DB, name string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", name))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, string(raw)); err != nil {
		t.Fatalf("apply %s: %v", name, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

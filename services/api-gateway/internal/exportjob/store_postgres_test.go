package exportjob

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

func TestPostgresExportJobReceiptsLeaseAndExpiry(t *testing.T) {
	admin, store, another := exportPostgres(t)
	owner := Owner{TenantID: uuid.NewString(), ActorID: uuid.NewString(), AuthorizationHash: strings.Repeat("a", 64)}
	otherActor, examID, schoolID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := admin.ExecContext(t.Context(), statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO tenant(id,tenant_id,code,name,status) VALUES($1,$1,$1::uuid::text,'合成导出租户','active')`, owner.TenantID)
	for _, actor := range []string{owner.ActorID, otherActor} {
		exec(`INSERT INTO app_user(id,tenant_id,username,display_name,password_hash,status) VALUES($1,$2,$1::uuid::text,'合成导出用户','synthetic-hash','active')`, actor, owner.TenantID)
	}
	exec(`INSERT INTO school(id,tenant_id,code,name,status) VALUES($1,$2,$1::uuid::text,'合成导出学校','active')`, schoolID, owner.TenantID)
	exec(`INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES($1,$2,$3,'合成导出考试','math','quiz',10,'grading','ai_assisted','manual_after_confirmation',$4)`, examID, owner.TenantID, schoolID, owner.ActorID)
	input := EnqueueInput{Owner: owner, Kind: KindAudit, IdempotencyKey: "export-click", Parameters: json.RawMessage(`{"action":"synthetic.changed","limit":10}`)}
	const attempts = 8
	jobs := make([]Job, attempts)
	errs := make([]error, attempts)
	stores := []*PostgresStore{store, another}
	var group sync.WaitGroup
	for index := range attempts {
		group.Go(func() { jobs[index], errs[index] = stores[index%len(stores)].Enqueue(t.Context(), input) })
	}
	group.Wait()
	for index, job := range jobs {
		if errs[index] != nil || job.ID == "" || job.ID != jobs[0].ID || job.Status != workerruntime.StatusQueued || !job.SnapshotAt.Equal(jobs[0].SnapshotAt) {
			t.Fatalf("concurrent request %d returned an incorrect receipt: id=%s status=%s err=%v", index, job.ID, job.Status, errs[index])
		}
	}
	var taskCount int
	if err := admin.QueryRowContext(t.Context(), `SELECT count(*) FROM agent_worker_task WHERE tenant_id=$1 AND queue_name=$2`, owner.TenantID, queueName).Scan(&taskCount); err != nil || taskCount != 1 {
		t.Fatalf("repeated clicks enqueued %d tasks: %v", taskCount, err)
	}
	input.Parameters = json.RawMessage(`{"limit":10,"action":"synthetic.changed"}`)
	if replay, err := store.Enqueue(t.Context(), input); err != nil || replay.ID != jobs[0].ID {
		t.Fatalf("semantic replay returned a different job: id=%s err=%v", replay.ID, err)
	}
	input.Parameters = json.RawMessage(`{"action":"different"}`)
	if _, err := store.Enqueue(t.Context(), input); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed request was accepted: %v", err)
	}
	for _, unauthorized := range []Owner{
		{TenantID: owner.TenantID, ActorID: otherActor, AuthorizationHash: owner.AuthorizationHash},
		{TenantID: owner.TenantID, ActorID: owner.ActorID, AuthorizationHash: strings.Repeat("b", 64)},
		{TenantID: uuid.NewString(), ActorID: owner.ActorID, AuthorizationHash: owner.AuthorizationHash},
	} {
		if _, err := store.Get(t.Context(), unauthorized, jobs[0].ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("foreign or changed grant read export: %v", err)
		}
	}
	var visible int
	if err := store.database.QueryRowContext(db.WithTenant(t.Context(), uuid.NewString()), `SELECT count(*) FROM export_job WHERE id=$1`, jobs[0].ID).Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("forced RLS returned foreign export: count=%d err=%v", visible, err)
	}
	first, err := store.Claim(t.Context(), "first", 60)
	if err != nil || first == nil || first.Job.ID != jobs[0].ID || first.Job.Status != workerruntime.StatusRunning {
		t.Fatalf("claim audit export: %v", err)
	}
	if err := store.Renew(t.Context(), *first, 120); err != nil {
		t.Fatalf("current worker could not renew its lease: %v", err)
	}
	if second, err := another.Claim(t.Context(), "second", 60); err != nil || second != nil {
		t.Fatalf("unexpired lease was taken over: claimed=%t err=%v", second != nil, err)
	}
	exec(`UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-INTERVAL '1 second' WHERE id=$1`, first.taskID)
	artifact := Artifact{FileID: uuid.NewString(), StorageBucket: "synthetic-exports", SHA256: strings.Repeat("c", 64), SizeBytes: 11 << 20, RowCount: 20000}
	if err := store.Complete(t.Context(), *first, artifact); !errors.Is(err, workerruntime.ErrLeaseExpired) {
		t.Fatalf("expired worker published a result: %v", err)
	}
	second, err := another.Claim(t.Context(), "second", 60)
	if err != nil || second == nil || second.Job.ID != first.Job.ID || second.token == first.token {
		t.Fatalf("reclaim expired export: %v", err)
	}
	if err := store.Complete(t.Context(), *first, artifact); !errors.Is(err, workerruntime.ErrLeaseMismatch) {
		t.Fatalf("old lease could publish after reclaim: %v", err)
	}
	if err := store.Renew(t.Context(), *first, 120); !errors.Is(err, workerruntime.ErrLeaseMismatch) {
		t.Fatalf("old worker could renew a reclaimed task: %v", err)
	}
	// 在源元数据写入前注入失败，确认运行时完成和产物发布一起回滚。
	triggerName := "export_failure_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	exec(`CREATE FUNCTION ` + triggerName + `() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic publication fault'; END $$`)
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), `DROP FUNCTION IF EXISTS `+triggerName+`() CASCADE`)
	})
	exec(`CREATE TRIGGER ` + triggerName + ` BEFORE UPDATE ON export_job FOR EACH ROW WHEN (NEW.id='` + jobs[0].ID + `'::uuid) EXECUTE FUNCTION ` + triggerName + `()`)
	if err := another.Complete(t.Context(), *second, artifact); err == nil {
		t.Fatal("injected publication error did not reach worker")
	}
	if status, err := store.Get(t.Context(), owner, jobs[0].ID); err != nil || status.Status != workerruntime.StatusRunning || status.Artifact != nil {
		t.Fatalf("publication failure retained a completed task or an artifact: status=%s err=%v", status.Status, err)
	}
	exec(`DROP TRIGGER ` + triggerName + ` ON export_job`)
	for range 2 {
		if err := another.Complete(t.Context(), *second, artifact); err != nil {
			t.Fatal(err)
		}
	}
	changed := artifact
	changed.FileID = uuid.NewString()
	if err := another.Complete(t.Context(), *second, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("successful receipt could be replaced by another file: %v", err)
	}
	created, err := store.Get(t.Context(), owner, jobs[0].ID)
	if err != nil || created.Status != workerruntime.StatusSucceeded || created.Artifact == nil || *created.Artifact != artifact || time.Until(created.ExpiresAt) < 23*time.Hour {
		t.Fatalf("published export is incomplete: status=%s err=%v", created.Status, err)
	}
	receipt, err := json.Marshal(created.Receipt("/download"))
	if err != nil || len(receipt) >= 1024 || strings.Contains(string(receipt), "synthetic-exports") || !strings.Contains(string(receipt), `"row_count":20000`) {
		t.Fatalf("receipt included private storage or missing metadata: %s err=%v", receipt, err)
	}
	exec(`UPDATE export_job SET created_at=clock_timestamp()-INTERVAL '2 days', expires_at=clock_timestamp()-INTERVAL '1 hour' WHERE id=$1`, created.ID)
	expired, err := store.Get(t.Context(), owner, created.ID)
	if err != nil || expired.Status != "expired" || expired.Receipt("/download").FileID != "" || expired.Receipt("/download").DownloadURL != "" {
		t.Fatalf("expired export returned downloadable metadata: status=%s err=%v", expired.Status, err)
	}
	report, err := store.Enqueue(t.Context(), EnqueueInput{Owner: owner, Kind: KindExamReport, ExamID: examID, IdempotencyKey: input.IdempotencyKey, Parameters: json.RawMessage(`{}`)})
	if err != nil || report.ID == created.ID || report.ExamID != examID || report.Status != workerruntime.StatusQueued {
		t.Fatalf("exam report job was not independently created: id=%s status=%s err=%v", report.ID, report.Status, err)
	}
	reportLease, err := store.Claim(t.Context(), "report", 60)
	if err != nil || reportLease == nil || reportLease.Job.ID != report.ID {
		t.Fatalf("claim report: %v", err)
	}
	if err := store.Fail(t.Context(), *reportLease, false); err != nil {
		t.Fatal(err)
	}
	if job, err := store.Get(t.Context(), owner, report.ID); err != nil || job.Status != workerruntime.StatusFailed || job.Artifact != nil {
		t.Fatalf("failed export retained a file: status=%s err=%v", job.Status, err)
	}

	// 打印、报表共享持久作业，领取分队列。使用台账版本复用 PDF，过期后保留旧回执并重新入队。
	printStore := NewPrintPackageStore(store.database)
	ledger := strings.Repeat("d", 64)
	params := json.RawMessage(`{"print_batch_id":"synthetic"}`)
	printed, err := printStore.EnqueuePrintPackage(t.Context(), owner, examID, ledger, params)
	if err != nil || printed.Status != workerruntime.StatusQueued || printed.Kind != KindPrintPackage {
		t.Fatalf("enqueue print: %#v, %v", printed, err)
	}
	if replay, err := printStore.EnqueuePrintPackage(t.Context(), owner, examID, ledger, params); err != nil || replay.ID != printed.ID {
		t.Fatalf("duplicate print must share job: %#v, %v", replay, err)
	}
	if lease, err := store.Claim(t.Context(), "csv-must-not-claim-print", 60); err != nil || lease != nil {
		t.Fatalf("CSV queue took a print job: %#v, %v", lease, err)
	}
	printLease, err := printStore.Claim(t.Context(), "print", 60)
	if err != nil || printLease == nil || printLease.Job.ID != printed.ID {
		t.Fatalf("claim print: %#v, %v", printLease, err)
	}
	artifact.FileID = uuid.NewString()
	artifact.RowCount = 0
	if err := printStore.Complete(t.Context(), *printLease, artifact); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("published a print artifact with zero pages: %v", err)
	}
	artifact.RowCount = 120
	if err := printStore.Complete(t.Context(), *printLease, artifact); err != nil {
		t.Fatal(err)
	}
	if replay, err := printStore.EnqueuePrintPackage(t.Context(), owner, examID, ledger, params); err != nil || replay.ID != printed.ID ||
		replay.Receipt("/download").PageCount == nil || *replay.Receipt("/download").PageCount != 120 {
		t.Fatalf("published PDF was not reused: %#v, %v", replay, err)
	}
	exec(`UPDATE export_job SET created_at=clock_timestamp()-INTERVAL '2 days', expires_at=clock_timestamp()-INTERVAL '1 hour' WHERE id=$1`, printed.ID)
	regenerated, err := printStore.EnqueuePrintPackage(t.Context(), owner, examID, ledger, params)
	if err != nil || regenerated.ID == printed.ID || regenerated.Status != workerruntime.StatusQueued {
		t.Fatalf("expired PDF was not refreshed: %#v, %v", regenerated, err)
	}
	if replay, err := printStore.EnqueuePrintPackage(t.Context(), owner, examID, ledger, params); err != nil || replay.ID != regenerated.ID {
		t.Fatalf("duplicate regeneration must share job: %#v, %v", replay, err)
	}
}

func exportPostgres(t *testing.T) (*sql.DB, *PostgresStore, *PostgresStore) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	location, err := url.Parse(dsn)
	if err != nil || !strings.HasSuffix(location.Path, "_test") {
		t.Fatal("export fixture requires an isolated PostgreSQL test database")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	role := "export_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	password := uuid.NewString()
	if _, err := admin.ExecContext(t.Context(), `CREATE ROLE `+role+` LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD '`+password+`'`); err != nil {
		t.Fatal("could not create an isolated export test role")
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), `DROP ROLE `+role); err != nil {
			t.Errorf("remove isolated export test role: %v", err)
		}
	})
	if _, err := admin.ExecContext(t.Context(), `GRANT edugrade_tenant_runtime TO `+role); err != nil {
		t.Fatal(err)
	}
	location.User = url.UserPassword(role, password)
	open := func() *PostgresStore {
		// 两个实例都要像导出 Worker 一样跨学校领租约，业务查询仍须显式绑定所属学校。
		runtime, closeRuntime, err := db.OpenMaintenancePostgres(config.PostgresConfig{DSN: location.String(), TenantRLSEnabled: true, MaxOpenConns: 6})
		if err != nil {
			t.Fatal("could not connect using the isolated export test role")
		}
		t.Cleanup(func() { _ = closeRuntime() })
		return NewPostgresStore(runtime)
	}
	return admin, open(), open()
}

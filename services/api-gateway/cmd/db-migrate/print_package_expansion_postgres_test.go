package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/fstest"

	"edugrade-enterprise/services/api-gateway/internal/exportjob"
	"edugrade-enterprise/services/api-gateway/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestMigratePostgresPrintPackageExpansionPreservesExportJobs(t *testing.T) {
	ctx, connection, cfg := migrationTestDatabase(t)
	plan, err := readMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	const expansion = "000248_print_package_export_job.sql"
	files := fstest.MapFS{}
	for _, item := range plan {
		if item.filename < expansion {
			files[item.filename] = &fstest.MapFile{Data: []byte(item.sql)}
		}
	}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("apply migrations through 000247: %v", err)
	}

	owner := exportjob.Owner{TenantID: uuid.NewString(), ActorID: uuid.NewString(), AuthorizationHash: strings.Repeat("a", 64)}
	schoolID, examID := uuid.NewString(), uuid.NewString()
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := connection.Exec(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO tenant(id,tenant_id,code,name,status) VALUES($1,$1,$1::uuid::text,'合成导出租户','active')`, owner.TenantID)
	exec(`INSERT INTO app_user(id,tenant_id,username,display_name,password_hash,status)
VALUES($1,$2,$1::uuid::text,'合成导出用户','synthetic-hash','active')`, owner.ActorID, owner.TenantID)
	exec(`INSERT INTO school(id,tenant_id,code,name,status) VALUES($1,$2,$1::uuid::text,'合成导出学校','active')`, schoolID, owner.TenantID)
	exec(`INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES($1,$2,$3,'合成导出考试','math','quiz',10,'grading','ai_assisted','manual_after_confirmation',$4)`, examID, owner.TenantID, schoolID, owner.ActorID)
	database, err := sql.Open("pgx", cfg.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	store := exportjob.NewPostgresStore(database)
	parameters := json.RawMessage(`{"fixture":true}`)
	legacyInputs := []exportjob.EnqueueInput{
		{Owner: owner, Kind: exportjob.KindAudit, IdempotencyKey: "audit", Parameters: parameters},
		{Owner: owner, Kind: exportjob.KindExamReport, IdempotencyKey: "report", ExamID: examID, Parameters: parameters},
	}
	legacyIDs := make([]string, len(legacyInputs))
	for index, input := range legacyInputs {
		job, err := store.Enqueue(ctx, input)
		if err != nil || job.ID == "" {
			t.Fatalf("000247 could not enqueue %s: %v", input.Kind, err)
		}
		legacyIDs[index] = job.ID
	}
	printStore := exportjob.NewPrintPackageStore(database)
	ledger := strings.Repeat("b", 64)
	// 扩展前数据库会拒绝打印类型，入队失败时也不能留下独立的后台任务。
	_, err = printStore.EnqueuePrintPackage(ctx, owner, examID, ledger, parameters)
	var constraint *pgconn.PgError
	if !errors.As(err, &constraint) || constraint.Code != "23514" || constraint.ConstraintName != "export_job_check" {
		t.Fatalf("000247 did not reject the new job kind at its schema boundary: %v", err)
	}
	var leakedTasks int
	if err := connection.QueryRow(ctx, `SELECT count(*) FROM agent_worker_task WHERE tenant_id=$1 AND queue_name='print-package'`, owner.TenantID).Scan(&leakedTasks); err != nil || leakedTasks != 0 {
		t.Fatalf("failed print request left %d worker tasks: %v", leakedTasks, err)
	}

	data, err := migrations.Files.ReadFile(expansion)
	if err != nil {
		t.Fatal(err)
	}
	files[expansion] = &fstest.MapFile{Data: data}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("apply 000248 expansion to populated database: %v", err)
	}
	for index, input := range legacyInputs {
		job, err := store.Enqueue(ctx, input)
		if err != nil || job.ID != legacyIDs[index] || job.Status != "queued" {
			t.Fatalf("000248 changed the existing %s receipt: id=%s status=%s err=%v", input.Kind, job.ID, job.Status, err)
		}
		input.IdempotencyKey += "-new"
		if added, err := store.Enqueue(ctx, input); err != nil || added.ID == "" || added.ID == job.ID {
			t.Fatalf("000248 broke new %s jobs: %v", input.Kind, err)
		}
	}
	job, err := printStore.EnqueuePrintPackage(ctx, owner, examID, ledger, parameters)
	if err != nil || job.ID == "" || job.Status != "queued" {
		t.Fatalf("000248 could not enqueue print package: id=%s status=%s err=%v", job.ID, job.Status, err)
	}

	// 旧迁移器无法解释新账本，回退时不能改写已发布的账本或作业。
	delete(files, expansion)
	if err := run(ctx, cfg, files, io.Discard); err == nil || !strings.Contains(err.Error(), expansion) || !strings.Contains(err.Error(), "absent from this release") {
		t.Fatalf("old migration set did not reject the expanded database: %v", err)
	}
	var expansionRecorded bool
	if err := connection.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migration WHERE filename=$1)`, expansion).Scan(&expansionRecorded); err != nil || !expansionRecorded {
		t.Fatalf("rejected rollback removed the expansion from the migration ledger: %v", err)
	}
	if after, err := printStore.Get(ctx, owner, job.ID); err != nil || after.Status != "queued" {
		t.Fatalf("rejected rollback changed the print job: status=%s err=%v", after.Status, err)
	}
}

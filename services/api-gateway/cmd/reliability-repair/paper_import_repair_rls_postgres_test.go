package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestPaperImportRepairTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin, runtimeDSN := repairPostgresFixture(t, dsn)
	tenant, actor, exam, asset := seedRepairImportTenant(t, admin)
	otherTenant, otherActor, otherExam, otherAsset := seedRepairImportTenant(t, admin)
	recover := seedRepairImport(t, admin, tenant, actor, exam, asset)
	reset := seedRepairImport(t, admin, tenant, actor, exam, asset)
	other := seedRepairImport(t, admin, otherTenant, otherActor, otherExam, otherAsset)

	// 已终结的旧任务须新建代次；同租户另一作业缺少派发任务，只需重置原代次。
	execRepairTestSQL(t, admin, `INSERT INTO agent_worker_task(tenant_id,task_type,queue_name,source_type,source_id,status,
  payload_schema_version,idempotency_key,created_by,paper_import_run_id,paper_import_generation,task_protocol_version)
VALUES($1,'layout','page-processing','paper_import_job',$2,'failed','paper-import-decode-v2','synthetic-failed-task',$3,$4,1,2)`,
		tenant, recover.ID, actor, recover.RunID)

	var output bytes.Buffer
	run := func(flags ...string) *json.Decoder {
		t.Helper()
		output.Reset()
		args := append([]string{"--database-url", runtimeDSN, "--tenant-id", strings.ToUpper(tenant)}, flags...)
		if err := runRepairCommand(args, &output, &output); err != nil {
			t.Fatal(err)
		}
		return json.NewDecoder(&output)
	}
	assertFindings := func(decoder *json.Decoder, want map[string]string) {
		t.Helper()
		var before struct {
			Count    int       `json:"count"`
			Findings []finding `json:"paper_import_findings"`
		}
		if err := decoder.Decode(&before); err != nil {
			t.Fatal(err)
		}
		if before.Count != len(want) || len(before.Findings) != len(want) {
			t.Fatalf("unexpected scoped repair report: %+v", before)
		}
		for _, f := range before.Findings {
			if f.TenantID != tenant || f.SourceCount != 1 || f.Action != want[f.ImportID] {
				t.Fatalf("unexpected scoped repair finding: %+v", f)
			}
		}
	}
	assertState := func(job paper.PaperImportJob, wantGeneration int64, wantDispatch string) {
		t.Helper()
		var generation int64
		var dispatch string
		err := admin.QueryRowContext(t.Context(), `SELECT j.current_generation,r.dispatch_status
FROM paper_import_job j JOIN paper_import_run r ON r.tenant_id=j.tenant_id AND r.paper_import_id=j.id
 AND r.generation=j.current_generation WHERE j.id=$1`, job.ID).Scan(&generation, &dispatch)
		if err != nil || generation != wantGeneration || dispatch != wantDispatch {
			t.Fatalf("repair state for %s = %d/%s, expected %d/%s, error=%v", job.ID, generation, dispatch, wantGeneration, wantDispatch, err)
		}
	}
	assertMutations := func(decoder *json.Decoder, want int) {
		t.Helper()
		var after struct {
			Applied   bool `json:"applied"`
			Mutations int  `json:"mutations"`
		}
		if err := decoder.Decode(&after); err != nil || !after.Applied || after.Mutations != want {
			t.Fatalf("repair result %+v, expected %d mutations, error=%v", after, want, err)
		}
	}

	findings := map[string]string{recover.ID: "create_recovery_generation", reset.ID: "reset_durable_dispatch_intent"}
	assertFindings(run(), findings)
	assertState(recover, 1, "queued")
	assertState(reset, 1, "queued")
	assertFindings(run("--import-id", other.ID), nil)

	applied := run("--apply", "--exam-id", strings.ToUpper(exam))
	assertFindings(applied, findings)
	assertMutations(applied, 2)
	assertState(recover, 2, "pending")
	assertState(reset, 1, "pending")
	assertState(other, 1, "queued")
	var oldStatus string
	if err := admin.QueryRowContext(t.Context(), `SELECT status FROM paper_import_run WHERE id=$1`, recover.RunID).Scan(&oldStatus); err != nil || oldStatus != "superseded" {
		t.Fatalf("historical run status=%q error=%v", oldStatus, err)
	}
	repeated := run("--apply")
	assertFindings(repeated, map[string]string{recover.ID: "await_dispatch_reconciler", reset.ID: "await_dispatch_reconciler"})
	assertMutations(repeated, 0)
	assertState(recover, 2, "pending")
	assertState(other, 1, "queued")
}

func repairPostgresFixture(t *testing.T, dsn string) (*sql.DB, string) {
	t.Helper()
	config, err := pgx.ParseConfig(dsn)
	databaseURL, urlErr := url.Parse(dsn)
	if err != nil || urlErr != nil || !strings.HasSuffix(config.Database, "_test") ||
		(databaseURL.Scheme != "postgres" && databaseURL.Scheme != "postgresql") {
		t.Fatal("repair regression requires a PostgreSQL URL for an isolated test database")
	}
	server, err := pgx.ConnectConfig(t.Context(), config)
	if err != nil {
		t.Fatal("open repair test cluster")
	}
	t.Cleanup(func() { _ = server.Close(context.Background()) })
	mark := strings.ReplaceAll(uuid.NewString(), "-", "")
	name := "paper_repair_" + mark + "_test"
	dbIdentifier := pgx.Identifier{name}.Sanitize()
	if _, err = server.Exec(t.Context(), "CREATE DATABASE "+dbIdentifier+" TEMPLATE template0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := server.Exec(ctx, "DROP DATABASE "+dbIdentifier+" WITH (FORCE)"); err != nil {
			t.Errorf("drop isolated repair database: %v", err)
		}
	})
	// 每次回归创建专用库和登录身份。清理只涉及由本用例生成的名称。
	adminConfig := config.Copy()
	adminConfig.Database = name
	adminConfig.RuntimeParams["search_path"] = "public"
	admin := stdlib.OpenDB(*adminConfig)
	t.Cleanup(func() { _ = admin.Close() })
	migrationEntries, err := migrations.Files.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range migrationEntries {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".sql") {
			continue
		}
		raw, err := migrations.Files.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := admin.ExecContext(t.Context(), string(raw)); err != nil {
			t.Fatalf("apply %s in isolated repair database: %v", file.Name(), err)
		}
	}
	login, password := "paper_repair_"+mark, uuid.NewString()
	role := pgx.Identifier{login}.Sanitize()
	if _, err = server.Exec(t.Context(), "CREATE ROLE "+role+" LOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS PASSWORD '"+password+"'"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := server.Exec(ctx, "DROP ROLE "+role); err != nil {
			t.Errorf("drop isolated repair login: %v", err)
		}
	})
	if _, err = server.Exec(t.Context(), "GRANT edugrade_tenant_runtime TO "+role); err != nil {
		t.Fatal(err)
	}
	databaseURL.User = url.UserPassword(login, password)
	databaseURL.Path = "/" + name
	databaseURL.RawPath = ""
	query := databaseURL.Query()
	for _, alias := range []string{"database", "dbname", "user", "password"} {
		query.Del(alias)
	}
	databaseURL.RawQuery = query.Encode()
	return admin, databaseURL.String()
}

func seedRepairImportTenant(t *testing.T, database *sql.DB) (tenant, actor, exam, asset string) {
	t.Helper()
	tenant, actor, exam, asset = uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	school := uuid.NewString()
	execRepairTestSQL(t, database, `INSERT INTO tenant(id,tenant_id,code,name,status) VALUES($1,$1,$2,'Synthetic repair tenant','active')`, tenant, tenant)
	execRepairTestSQL(t, database, `INSERT INTO school(id,tenant_id,code,name,status) VALUES($1,$2,$3,'Synthetic repair school','active')`, school, tenant, school)
	execRepairTestSQL(t, database, `INSERT INTO app_user(id,tenant_id,school_id,username,display_name,password_hash,status)
VALUES($1,$2,$3,'repair-operator','Synthetic repair operator','unused','active')`, actor, tenant, school)
	execRepairTestSQL(t, database, `INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES($1,$2,$3,'Synthetic repair exam','mathematics','quiz',10,'draft','human_review_required','manual_after_confirmation',$4)`,
		exam, tenant, school, actor)
	execRepairTestSQL(t, database, `INSERT INTO file_asset(id,tenant_id,school_id,exam_id,owner_type,owner_id,original_name,content_type,
  size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by)
VALUES($1,$2,$3,$4,'exam',$4,'synthetic.png','image/png',1,repeat('a',64),'synthetic',$5,'private',$6)`,
		asset, tenant, school, exam, asset, actor)
	return
}

func seedRepairImport(t *testing.T, database *sql.DB, tenant, actor, exam, asset string) paper.PaperImportJob {
	t.Helper()
	job, err := paper.NewPostgresStore(database).CreatePaperImport(t.Context(), tenant, exam, actor, paper.CreatePaperImportInput{
		Subject: "mathematics", Sources: []paper.CreatePaperImportSourceInput{{FileAssetID: asset, RoleHint: "question"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	execRepairTestSQL(t, database, `UPDATE paper_import_run SET dispatch_status='queued' WHERE id=$1`, job.RunID)
	return job
}

func execRepairTestSQL(t *testing.T, database *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := database.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

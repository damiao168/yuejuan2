package main

import (
	_ "embed"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/fstest"

	"edugrade-enterprise/services/api-gateway/migrations"
	"github.com/jackc/pgx/v5/pgconn"
)

//go:embed testdata/exam_session_report_rls_probe.sql
var examSessionReportRLSProbe string

const examSessionReportRLSMigration = "000300_exam_session_report_tenant_rls.sql"
const examSessionReportPreviousMigration = "000299_subjective_batch_tenant_rls.sql"

func TestMigratePostgresExamSessionReportTenantRLS(t *testing.T) {
	seed, assertions, found := strings.Cut(examSessionReportRLSProbe, "-- AFTER MIGRATION")
	if !found {
		t.Fatal("exam session and report probe is missing its migration boundary")
	}
	// 复用两租户现有学校和年级夹具。历史报告包含可空关系及软删除行，场次包含公开模板和归档状态。
	testPostgresTenantRLSUpgrade(t, examSessionReportPreviousMigration, examSessionReportRLSMigration,
		examStudentAttendanceRLSSeed+"\n"+seed, assertions)
}

func TestMigratePostgresExamSessionReportRejectsCrossTenantHistoricalExam(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	plan, err := readMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, item := range plan {
		if item.filename >= examSessionReportRLSMigration {
			break
		}
		files[item.filename] = &fstest.MapFile{Data: []byte(item.sql)}
	}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("apply previous schema: %v", err)
	}
	// 旧单列考试关系可接受另一租户的考试。同租户作者保留既有审计约束，升级失败应保留原记录。
	if _, err := conn.Exec(ctx, examStudentAttendanceRLSSeed+`
INSERT INTO public.report(tenant_id,exam_id,report_type,scope_type,status,generated_by)
SELECT a.tenant_id,b.exam_id,'export','exam','succeeded',a.actor_id
FROM pg_temp.attendance_fixture a CROSS JOIN pg_temp.attendance_fixture b WHERE a.n=1 AND b.n=2;`); err != nil {
		t.Fatalf("seed historical cross-tenant report exam: %v", err)
	}
	body, err := migrations.Files.ReadFile(examSessionReportRLSMigration)
	if err != nil {
		t.Fatal(err)
	}
	files[examSessionReportRLSMigration] = &fstest.MapFile{Data: body}
	var databaseErr *pgconn.PgError
	if err := run(ctx, cfg, files, io.Discard); !errors.As(err, &databaseErr) || databaseErr.Code != "23503" || databaseErr.ConstraintName != "report_tenant_exam_fkey" {
		t.Fatalf("cross-tenant historical exam reference must stop migration: %v", err)
	}
	var latest string
	var policyApplied, examPreserved, previousKey bool
	if err := conn.QueryRow(ctx, `SELECT (SELECT max(filename) FROM public.schema_migration),
 EXISTS(SELECT FROM pg_class WHERE oid IN ('public.exam_session'::regclass,'public.report'::regclass) AND relforcerowsecurity),
 EXISTS(SELECT FROM public.report r JOIN public.exam e ON e.id=r.exam_id WHERE e.tenant_id<>r.tenant_id),
 EXISTS(SELECT FROM pg_constraint WHERE conrelid='public.report'::regclass AND conname='report_exam_id_fkey')`).
		Scan(&latest, &policyApplied, &examPreserved, &previousKey); err != nil || latest != examSessionReportPreviousMigration || policyApplied || !examPreserved || !previousKey {
		t.Fatalf("unexpected state after rejected migration: latest=%q applied=%v examPreserved=%v previousKey=%v err=%v", latest, policyApplied, examPreserved, previousKey, err)
	}
}

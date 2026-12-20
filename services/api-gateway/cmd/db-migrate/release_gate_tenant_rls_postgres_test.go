package main

import (
	_ "embed"
	"io"
	"strings"
	"testing"
	"testing/fstest"

	"edugrade-enterprise/services/api-gateway/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

//go:embed testdata/release_gate_rls_seed.sql
var releaseGateRLSSeed string

//go:embed testdata/release_gate_rls_verify.sql
var releaseGateRLSVerify string

//go:embed testdata/release_gate_rls_audit.sql
var releaseGateRLSAudit string

func TestMigratePostgresReleaseGateTenantRLS(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	const previous = "000254_grading_evaluation_details_tenant_rls.sql"
	const migration = "000255_release_gate_tenant_rls.sql"
	plan, err := readMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, item := range plan {
		if item.filename < migration {
			files[item.filename] = &fstest.MapFile{Data: []byte(item.sql)}
		}
	}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("apply through 000254: %v", err)
	}
	assertLedger := func(want string) {
		t.Helper()
		var latest string
		if err := conn.QueryRow(ctx, `SELECT max(filename) FROM public.schema_migration`).Scan(&latest); err != nil || latest != want {
			t.Fatalf("latest migration=%q want=%q err=%v", latest, want, err)
		}
	}
	assertLedger(previous)

	// 历史行先提交。正式迁移器用独立连接升级，之后再按两个租户核对原行。
	if _, err := conn.Exec(ctx, releaseGateRLSSeed); err != nil {
		t.Fatalf("seed both tenants under 000254: %v", err)
	}
	body, err := migrations.Files.ReadFile(migration)
	if err != nil {
		t.Fatal(err)
	}
	files[migration] = &fstest.MapFile{Data: body}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("upgrade populated 000254 database: %v", err)
	}
	assertLedger(migration)

	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	exec := func(stage, query string) {
		t.Helper()
		if _, err := tx.Exec(ctx, query); err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
	}
	exec("select API runtime role", "SET LOCAL ROLE edugrade_tenant_runtime")
	exec("verify historical rows, RLS catalog and scoped writes", releaseGateRLSVerify)
	exec("restore test administration role", "RESET ROLE")

	// 用事务内角色接管审计投影，防止超级用户身份掩盖缺失的租户绑定。
	// 回滚复原函数所有者，也清理临时授权和集群角色。
	definer := pgx.Identifier{"release_gate_probe_" + strings.ReplaceAll(uuid.NewString(), "-", "")}.Sanitize()
	for _, statement := range []string{
		"CREATE ROLE " + definer + " NOLOGIN NOSUPERUSER NOBYPASSRLS",
		"GRANT USAGE ON SCHEMA public TO " + definer,
		"GRANT SELECT ON public.exam,public.release_gate_evidence,public.release_gate_waiver_request TO " + definer,
		"GRANT INSERT ON public.audit_log_scope TO " + definer,
		"GRANT EXECUTE ON FUNCTION public.edugrade_tenant_matches(uuid),public.resolve_audit_target_scope(uuid,text,uuid) TO " + definer,
		"ALTER FUNCTION public.project_audit_log_scope() OWNER TO " + definer,
	} {
		exec("prepare non-bypass audit projector", statement)
	}
	exec("select API runtime role for audit append", "SET LOCAL ROLE edugrade_tenant_runtime")
	exec("verify audit target resolution and caller context restoration", releaseGateRLSAudit)
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("restore audit owner and discard probe role: %v", err)
	}
}

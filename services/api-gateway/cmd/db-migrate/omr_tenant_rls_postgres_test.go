package main

import (
	_ "embed"
	"io"
	"strings"
	"testing"
	"testing/fstest"

	"edugrade-enterprise/services/api-gateway/migrations"
	"github.com/google/uuid"
)

//go:embed testdata/omr_rls_seed.sql
var omrRLSSeed string

//go:embed testdata/omr_rls_verify.sql
var omrRLSVerify string

func TestMigratePostgresOMRTenantRLS(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	const previous = "000262_print_ledger_tenant_rls.sql"
	const migration = "000263_omr_tenant_rls.sql"
	plan, err := readMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, item := range plan {
		if item.filename >= migration {
			break
		}
		files[item.filename] = &fstest.MapFile{Data: []byte(item.sql)}
	}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("apply through 000262: %v", err)
	}
	assertLedger := func(want string) {
		t.Helper()
		var latest string
		if err := conn.QueryRow(ctx, `SELECT max(filename) FROM public.schema_migration`).Scan(&latest); err != nil || latest != want {
			t.Fatalf("latest migration=%q want=%q err=%v", latest, want, err)
		}
	}
	assertLedger(previous)

	// 在升级前提交两租户的运行和校准事实。正式迁移器另开连接，当前连接保留整行快照。
	seed, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = seed.Rollback(ctx) }()
	if _, err := seed.Exec(ctx, omrRLSSeed); err != nil {
		t.Fatalf("create historical OMR fixtures: %v", err)
	}
	if err := seed.Commit(ctx); err != nil {
		t.Fatalf("commit historical OMR fixtures: %v", err)
	}
	body, err := migrations.Files.ReadFile(migration)
	if err != nil {
		t.Fatal(err)
	}
	files[migration] = &fstest.MapFile{Data: body}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("upgrade populated 000262 database: %v", err)
	}
	assertLedger(migration)

	// 测试角色只在本事务内生效，回滚也会恢复审计投影函数所有者。
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	verifySQL := strings.NewReplacer(
		"phase022_000263_login", "omr_rls_login_"+suffix,
		"phase022_000263_definer", "omr_rls_definer_"+suffix,
	).Replace(omrRLSVerify)
	verify, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = verify.Rollback(ctx) }()
	if _, err := verify.Exec(ctx, verifySQL); err != nil {
		t.Fatalf("verify historical OMR, scoped task completion and audit: %v", err)
	}
	if err := verify.Rollback(ctx); err != nil {
		t.Fatalf("restore audit projector owner and role grants: %v", err)
	}
}

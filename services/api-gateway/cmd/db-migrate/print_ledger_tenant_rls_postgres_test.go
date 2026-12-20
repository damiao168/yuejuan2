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

//go:embed testdata/print_ledger_rls_seed.sql
var printLedgerRLSSeed string

//go:embed testdata/print_ledger_rls_verify.sql
var printLedgerRLSVerify string

func TestMigratePostgresPrintLedgerTenantRLS(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	const previous = "000261_auth_grant_cache_journal.sql"
	const migration = "000262_print_ledger_tenant_rls.sql"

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
		t.Fatalf("apply through 000261: %v", err)
	}
	assertLedger := func(want string) {
		t.Helper()
		var latest string
		if err := conn.QueryRow(ctx, `SELECT max(filename) FROM public.schema_migration`).Scan(&latest); err != nil || latest != want {
			t.Fatalf("latest migration=%q want=%q err=%v", latest, want, err)
		}
	}
	assertLedger(previous)

	// 先提交签发台账和排队作业，再用正式迁移器另开连接执行升级。
	seed, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = seed.Rollback(ctx) }()
	if _, err := seed.Exec(ctx, printLedgerRLSSeed); err != nil {
		t.Fatalf("create historical print ledger fixtures: %v", err)
	}
	if err := seed.Commit(ctx); err != nil {
		t.Fatalf("commit historical print ledger fixtures: %v", err)
	}

	body, err := migrations.Files.ReadFile(migration)
	if err != nil {
		t.Fatal(err)
	}
	files[migration] = &fstest.MapFile{Data: body}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("upgrade populated 000261 database: %v", err)
	}
	assertLedger(migration)

	// 角色、权限和台账更新探针均回滚，以免污染共享 PostgreSQL 实例。
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	verifySQL := strings.ReplaceAll(printLedgerRLSVerify, "phase022_000262_login", "print_ledger_login_"+suffix)
	verify, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = verify.Rollback(ctx) }()
	if _, err := verify.Exec(ctx, verifySQL); err != nil {
		t.Fatalf("verify print ledger isolation, historical rows, and worker tenant: %v", err)
	}
	if err := verify.Rollback(ctx); err != nil {
		t.Fatalf("restore original print ledger state and grants: %v", err)
	}
}

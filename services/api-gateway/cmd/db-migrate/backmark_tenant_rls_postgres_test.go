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

//go:embed testdata/backmark_rls_seed.sql
var backmarkRLSSeed string

//go:embed testdata/backmark_rls_verify.sql
var backmarkRLSVerify string

func TestMigratePostgresBackmarkTenantRLS(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	const previous = "000257_answer_group_tenant_rls.sql"
	const migration = "000258_backmark_tenant_rls.sql"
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
		t.Fatalf("apply through 000257: %v", err)
	}
	assertLedger := func(want string) {
		t.Helper()
		var latest string
		if err := conn.QueryRow(ctx, `SELECT max(filename) FROM public.schema_migration`).Scan(&latest); err != nil || latest != want {
			t.Fatalf("latest migration=%q want=%q err=%v", latest, want, err)
		}
	}
	assertLedger(previous)

	// 先提交两租户的旧回评，再由独立连接升级。当前连接保留临时表中的整行快照。
	seed, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = seed.Rollback(ctx) }()
	if _, err := seed.Exec(ctx, backmarkRLSSeed); err != nil {
		t.Fatalf("create both tenants' historical backmark rows: %v", err)
	}
	if err := seed.Commit(ctx); err != nil {
		t.Fatalf("commit historical backmark fixtures: %v", err)
	}

	body, err := migrations.Files.ReadFile(migration)
	if err != nil {
		t.Fatal(err)
	}
	files[migration] = &fstest.MapFile{Data: body}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("upgrade populated 000257 database: %v", err)
	}
	assertLedger(migration)

	// 并行库共享角色命名空间。在事务内替换投影函数的所有者，回滚时恢复角色和授权。
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	verifySQL := strings.NewReplacer(
		"phase022_000258_login", "backmark_rls_login_"+suffix,
		"phase022_000258_definer", "backmark_rls_definer_"+suffix,
	).Replace(backmarkRLSVerify)
	verify, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = verify.Rollback(ctx) }()
	if _, err := verify.Exec(ctx, verifySQL); err != nil {
		t.Fatalf("verify historical rows, tenant isolation, quality reads and audit projection: %v", err)
	}
	if err := verify.Rollback(ctx); err != nil {
		t.Fatalf("restore audit projector owner: %v", err)
	}
}

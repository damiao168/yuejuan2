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

//go:embed testdata/regrade_appeal_rls_seed.sql
var regradeAppealRLSSeed string

//go:embed testdata/regrade_appeal_rls_verify.sql
var regradeAppealRLSVerify string

func TestMigratePostgresRegradeAppealTenantRLS(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	const previous = "000255_release_gate_tenant_rls.sql"
	const migration = "000256_regrade_appeal_tenant_rls.sql"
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
		t.Fatalf("apply through 000255: %v", err)
	}
	assertLedger := func(want string) {
		t.Helper()
		var latest string
		if err := conn.QueryRow(ctx, `SELECT max(filename) FROM public.schema_migration`).Scan(&latest); err != nil || latest != want {
			t.Fatalf("latest migration=%q want=%q err=%v", latest, want, err)
		}
	}
	assertLedger(previous)

	// 提交旧版本业务行，再由独立迁移连接升级。此连接保留临时表用于逐行核对。
	seed, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = seed.Rollback(ctx) }()
	if _, err := seed.Exec(ctx, regradeAppealRLSSeed); err != nil {
		t.Fatalf("create both tenants' historical rows: %v", err)
	}
	if err := seed.Commit(ctx); err != nil {
		t.Fatalf("commit historical fixtures: %v", err)
	}
	body, err := migrations.Files.ReadFile(migration)
	if err != nil {
		t.Fatal(err)
	}
	files[migration] = &fstest.MapFile{Data: body}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("upgrade populated 000255 database: %v", err)
	}
	assertLedger(migration)

	// 临时角色在集群内不能重名。回滚验证事务同时复原投影函数的所有者和授权。
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	verifySQL := strings.NewReplacer(
		"phase022_000256_login", "regrade_rls_login_"+suffix,
		"phase022_000256_definer", "regrade_rls_definer_"+suffix,
	).Replace(regradeAppealRLSVerify)
	verify, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = verify.Rollback(ctx) }()
	if _, err := verify.Exec(ctx, verifySQL); err != nil {
		t.Fatalf("verify historical rows, tenant writes and audit projection: %v", err)
	}
	if err := verify.Rollback(ctx); err != nil {
		t.Fatalf("restore audit projector owner: %v", err)
	}
}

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

//go:embed testdata/seed_quality_rls_seed.sql
var seedQualityRLSSeed string

//go:embed testdata/seed_quality_rls_verify.sql
var seedQualityRLSVerify string

func TestMigratePostgresSeedQualityTenantRLS(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	const previous = "000263_omr_tenant_rls.sql"
	const migration = "000264_seed_quality_tenant_rls.sql"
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
		t.Fatalf("apply through 000263: %v", err)
	}
	assertLedger := func(want string) {
		t.Helper()
		var latest string
		if err := conn.QueryRow(ctx, `SELECT max(filename) FROM public.schema_migration`).Scan(&latest); err != nil || latest != want {
			t.Fatalf("latest migration=%q want=%q err=%v", latest, want, err)
		}
	}
	assertLedger(previous)

	// 两租户的策略、游标和盲测历史先提交，正式迁移器另开连接后才可升级并比较整行。
	seed, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = seed.Rollback(ctx) }()
	if _, err := seed.Exec(ctx, seedQualityRLSSeed); err != nil {
		t.Fatalf("create historical Seed quality fixtures: %v", err)
	}
	if err := seed.Commit(ctx); err != nil {
		t.Fatalf("commit historical Seed quality fixtures: %v", err)
	}
	body, err := migrations.Files.ReadFile(migration)
	if err != nil {
		t.Fatal(err)
	}
	files[migration] = &fstest.MapFile{Data: body}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("upgrade populated 000263 database: %v", err)
	}
	assertLedger(migration)

	// 角色和提交、归档探针在同一测试事务内回滚，角色名称隔离并行测试。
	role := "seed_quality_rls_login_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	verifySQL := strings.ReplaceAll(seedQualityRLSVerify, "phase022_000264_login", role)
	verify, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = verify.Rollback(ctx) }()
	if _, err := verify.Exec(ctx, verifySQL); err != nil {
		t.Fatalf("verify historical Seed quality, scoped submission and archive: %v", err)
	}
	if err := verify.Rollback(ctx); err != nil {
		t.Fatalf("restore Seed quality fixtures and role grants: %v", err)
	}
}

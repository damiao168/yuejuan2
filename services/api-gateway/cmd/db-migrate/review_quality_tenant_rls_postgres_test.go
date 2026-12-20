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

//go:embed testdata/review_quality_rls_seed.sql
var reviewQualityRLSSeed string

//go:embed testdata/review_quality_rls_verify.sql
var reviewQualityRLSVerify string

func TestMigratePostgresReviewQualityTenantRLS(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	const previous = "000259_grader_calibration_tenant_rls.sql"
	const migration = "000260_review_quality_tenant_rls.sql"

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
		t.Fatalf("apply through 000259: %v", err)
	}
	assertLedger := func(want string) {
		t.Helper()
		var latest string
		if err := conn.QueryRow(ctx, `SELECT max(filename) FROM public.schema_migration`).Scan(&latest); err != nil || latest != want {
			t.Fatalf("latest migration=%q want=%q err=%v", latest, want, err)
		}
	}
	assertLedger(previous)

	// 先提交两租户的双评和质量记录。正式迁移器另开连接，历史快照保留在本连接。
	seed, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = seed.Rollback(ctx) }()
	if _, err := seed.Exec(ctx, reviewQualityRLSSeed); err != nil {
		t.Fatalf("create historical review-quality fixtures: %v", err)
	}
	if err := seed.Commit(ctx); err != nil {
		t.Fatalf("commit historical review-quality fixtures: %v", err)
	}

	body, err := migrations.Files.ReadFile(migration)
	if err != nil {
		t.Fatal(err)
	}
	files[migration] = &fstest.MapFile{Data: body}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("upgrade populated 000259 database: %v", err)
	}
	assertLedger(migration)

	// 登录角色和审计函数所有者都禁止绕过 RLS，验证结束时回滚临时授权。
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	verifySQL := strings.NewReplacer(
		"phase022_000260_login", "review_quality_login_"+suffix,
		"phase022_000260_definer", "review_quality_definer_"+suffix,
	).Replace(reviewQualityRLSVerify)
	verify, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = verify.Rollback(ctx) }()
	if _, err := verify.Exec(ctx, verifySQL); err != nil {
		t.Fatalf("verify historical review quality, tenant isolation and audit scope: %v", err)
	}
	if err := verify.Rollback(ctx); err != nil {
		t.Fatalf("restore audit projector owner and role grants: %v", err)
	}
}

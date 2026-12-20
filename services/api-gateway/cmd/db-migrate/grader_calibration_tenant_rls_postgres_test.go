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

//go:embed testdata/grader_calibration_rls_seed.sql
var graderCalibrationRLSSeed string

//go:embed testdata/grader_calibration_rls_verify.sql
var graderCalibrationRLSVerify string

func TestMigratePostgresGraderCalibrationTenantRLS(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	const previous = "000258_backmark_tenant_rls.sql"
	const migration = "000259_grader_calibration_tenant_rls.sql"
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
		t.Fatalf("apply through 000258: %v", err)
	}
	assertLedger := func(want string) {
		t.Helper()
		var latest string
		if err := conn.QueryRow(ctx, `SELECT max(filename) FROM public.schema_migration`).Scan(&latest); err != nil || latest != want {
			t.Fatalf("latest migration=%q want=%q err=%v", latest, want, err)
		}
	}
	assertLedger(previous)

	// 先提交现存校准和标准卷，再使用独立迁移连接升级。此连接保留升级前的行快照。
	seed, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = seed.Rollback(ctx) }()
	if _, err := seed.Exec(ctx, graderCalibrationRLSSeed); err != nil {
		t.Fatalf("create both tenants' historical calibration and Gold fixtures: %v", err)
	}
	if err := seed.Commit(ctx); err != nil {
		t.Fatalf("commit historical calibration fixtures: %v", err)
	}

	body, err := migrations.Files.ReadFile(migration)
	if err != nil {
		t.Fatal(err)
	}
	files[migration] = &fstest.MapFile{Data: body}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("upgrade populated 000258 database: %v", err)
	}
	assertLedger(migration)

	// 集群内为本次验证生成独立角色名；事务回滚同时恢复投影函数所有者和授权。
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	verifySQL := strings.NewReplacer(
		"phase022_000259_login", "calibration_rls_login_"+suffix,
		"phase022_000259_definer", "calibration_rls_definer_"+suffix,
	).Replace(graderCalibrationRLSVerify)
	verify, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = verify.Rollback(ctx) }()
	if _, err := verify.Exec(ctx, verifySQL); err != nil {
		t.Fatalf("verify historical calibration, tenant isolation, Gold revocation and audit scope: %v", err)
	}
	if err := verify.Rollback(ctx); err != nil {
		t.Fatalf("restore audit projector owner: %v", err)
	}
}

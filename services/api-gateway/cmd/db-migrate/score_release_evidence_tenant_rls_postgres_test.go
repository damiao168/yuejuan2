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

//go:embed testdata/score_release_evidence_rls_seed.sql
var scoreReleaseEvidenceRLSSeed string

//go:embed testdata/score_release_evidence_rls_verify.sql
var scoreReleaseEvidenceRLSVerify string

//go:embed testdata/score_release_current_rls_seed.sql
var scoreReleaseCurrentRLSSeed string

//go:embed testdata/score_release_current_rls_verify.sql
var scoreReleaseCurrentRLSVerify string

func TestMigratePostgresScoreReleaseEvidenceTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000264_seed_quality_tenant_rls.sql",
		"000265_score_release_evidence_tenant_rls.sql", scoreReleaseEvidenceRLSSeed, scoreReleaseEvidenceRLSVerify)
}

func TestMigratePostgresScoreReleaseCurrentTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000265_score_release_evidence_tenant_rls.sql",
		"000266_score_release_current_tenant_rls.sql", scoreReleaseEvidenceRLSSeed+"\n"+scoreReleaseCurrentRLSSeed, scoreReleaseCurrentRLSVerify)
}

func testPostgresTenantRLSUpgrade(t *testing.T, previous, migration, seedSQL, verifySQL string) {
	t.Helper()
	ctx, conn, cfg := migrationTestDatabase(t)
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
		t.Fatalf("apply through %s: %v", previous, err)
	}
	assertLedger := func(want string) {
		t.Helper()
		var latest string
		if err := conn.QueryRow(ctx, `SELECT max(filename) FROM public.schema_migration`).Scan(&latest); err != nil || latest != want {
			t.Fatalf("latest migration=%q want=%q err=%v", latest, want, err)
		}
	}
	assertLedger(previous)

	// 提交两租户的历史事实后，由正式迁移器另开连接升级。临时快照保留在验证连接。
	seed, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = seed.Rollback(ctx) }()
	if _, err := seed.Exec(ctx, seedSQL); err != nil {
		t.Fatalf("seed historical tenant evidence: %v", err)
	}
	if err := seed.Commit(ctx); err != nil {
		t.Fatalf("commit historical tenant evidence: %v", err)
	}
	body, err := migrations.Files.ReadFile(migration)
	if err != nil {
		t.Fatal(err)
	}
	files[migration] = &fstest.MapFile{Data: body}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("upgrade populated database to %s: %v", migration, err)
	}
	assertLedger(migration)

	// 切换会话身份后验证策略，避免由超级用户身份掩盖越权。回滚清理探针角色及写入。
	role := "release_evidence_probe_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	verifySQL = strings.ReplaceAll(verifySQL, "phase022_release_rls_probe", role)
	verify, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = verify.Rollback(ctx) }()
	if _, err := verify.Exec(ctx, verifySQL); err != nil {
		t.Fatalf("verify preserved data and tenant access: %v", err)
	}
	if err := verify.Rollback(ctx); err != nil {
		t.Fatalf("discard tenant evidence probes and role: %v", err)
	}
}

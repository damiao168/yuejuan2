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

//go:embed testdata/scoring_run_rls_probe.sql
var scoringRunRLSProbe string

const (
	scoringRunRLSPrevious  = "000307_managed_model_api_config_tenant_rls.sql"
	scoringRunRLSMigration = "000308_scoring_run_tenant_rls.sql"
)

func scoringRunRLSFixture(t *testing.T) (string, string) {
	t.Helper()
	batch, _, batchFound := strings.Cut(subjectiveBatchRLSProbe, "-- AFTER MIGRATION")
	seed, assertions, found := strings.Cut(scoringRunRLSProbe, "-- AFTER MIGRATION")
	if !batchFound || !found {
		t.Fatal("scoring run probe is missing its migration boundary")
	}
	// 复用两个租户的真实答卷、运行和批次，确保试改引用的样本批次与操作者也属于本租户。
	return strings.Join([]string{gradingAnswerRuleRLSSeed, batch, seed}, "\n"), assertions
}

func TestMigratePostgresScoringRunTenantRLS(t *testing.T) {
	seed, assertions := scoringRunRLSFixture(t)
	testPostgresTenantRLSUpgrade(t, scoringRunRLSPrevious, scoringRunRLSMigration, seed, assertions)
}

func TestMigratePostgresScoringRunRejectsCrossTenantHistoricalTrial(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	plan, err := readMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, item := range plan {
		if item.filename >= scoringRunRLSMigration {
			break
		}
		files[item.filename] = &fstest.MapFile{Data: []byte(item.sql)}
	}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("apply previous schema: %v", err)
	}
	seed, _ := scoringRunRLSFixture(t)
	// 只改运行归属。旧单列外键接受该行，新外键必须拒绝，不能由迁移猜测哪一方的数据有误。
	tag, err := conn.Exec(ctx, seed+`
UPDATE public.scoring_ai_trial trial SET scoring_run_id=other.scoring_run_id
FROM pg_temp.scoring_run_history own CROSS JOIN pg_temp.scoring_run_history other
WHERE own.n=1 AND other.n=2 AND trial.id=own.trial_id;`)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("seed mismatched scoring trial: rows=%d err=%v", tag.RowsAffected(), err)
	}
	body, err := migrations.Files.ReadFile(scoringRunRLSMigration)
	if err != nil {
		t.Fatal(err)
	}
	files[scoringRunRLSMigration] = &fstest.MapFile{Data: body}
	var databaseErr *pgconn.PgError
	if err := run(ctx, cfg, files, io.Discard); !errors.As(err, &databaseErr) || databaseErr.Code != "23503" ||
		databaseErr.ConstraintName != "scoring_ai_trial_tenant_run_fkey" {
		t.Fatalf("cross-tenant trial must stop migration: %v", err)
	}
	var latest string
	var unchanged bool
	err = conn.QueryRow(ctx, `SELECT (SELECT max(filename) FROM public.schema_migration),
    (SELECT NOT relrowsecurity AND NOT relforcerowsecurity FROM pg_class WHERE oid='public.scoring_run'::regclass)
    AND EXISTS (SELECT FROM pg_constraint WHERE conrelid='public.scoring_ai_trial'::regclass
        AND conname='scoring_ai_trial_scoring_run_id_fkey' AND convalidated)
    AND NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid='public.scoring_ai_trial'::regclass
        AND conname='scoring_ai_trial_tenant_run_fkey')
    AND EXISTS (SELECT FROM public.scoring_ai_trial t JOIN pg_temp.scoring_run_history own ON own.trial_id=t.id
        JOIN pg_temp.scoring_run_history other ON other.scoring_run_id=t.scoring_run_id
        WHERE own.n=1 AND other.n=2 AND t.tenant_id=own.tenant_id)`).Scan(&latest, &unchanged)
	if err != nil || latest != scoringRunRLSPrevious || !unchanged {
		t.Fatalf("rejected upgrade: latest=%q unchanged=%v err=%v", latest, unchanged, err)
	}
}

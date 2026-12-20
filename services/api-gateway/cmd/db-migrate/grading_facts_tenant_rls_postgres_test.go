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

//go:embed testdata/grading_facts_rls_probe.sql
var gradingFactsRLSProbe string

const gradingFactsRLSMigration = "000298_grading_facts_tenant_rls.sql"

func TestMigratePostgresGradingFactsTenantRLS(t *testing.T) {
	material, _, materialBoundary := strings.Cut(examMaterialRLSProbe, "-- AFTER MIGRATION")
	seed, assertions, found := strings.Cut(gradingFactsRLSProbe, "-- AFTER MIGRATION")
	if !materialBoundary || !found {
		t.Fatal("grading facts probe is missing its migration boundary")
	}
	// 评分证据引用历史答卷、试题快照和有效文件。保持这些父行真实存在，才可验证旧数据升级。
	historical := strings.Join([]string{questionAssessmentMaterialRLSSeed, subjectAssessmentConfigRLSSeed, material, seed}, "\n")
	testPostgresTenantRLSUpgrade(t, "000297_exam_material_tenant_rls.sql",
		gradingFactsRLSMigration, historical, assertions)
}

func TestMigratePostgresGradingFactsRejectsCrossTenantHistoricalActor(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	plan, err := readMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, item := range plan {
		if item.filename >= gradingFactsRLSMigration {
			break
		}
		files[item.filename] = &fstest.MapFile{Data: []byte(item.sql)}
	}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("apply previous schema: %v", err)
	}
	// 旧外键允许错误归属。升级必须退出并保留原始行供维护确认，不能静默改作者或留下半套策略。
	if _, err := conn.Exec(ctx, questionAssessmentMaterialRLSSeed+`
INSERT INTO public.grading_evaluation_run(tenant_id,run_key,display_name,model_reference,prompt_version,rubric_version,
  dataset_reference,dataset_sha256,created_by)
SELECT a.tenant_id,'invalid-legacy-actor','Legacy attribution','synthetic-endpoint','p1','r1',
  'synthetic-dataset',repeat('a',64),b.actor_id
FROM pg_temp.question_material_fixture a CROSS JOIN pg_temp.question_material_fixture b WHERE a.n=1 AND b.n=2;`); err != nil {
		t.Fatalf("seed historical cross-tenant actor: %v", err)
	}
	body, err := migrations.Files.ReadFile(gradingFactsRLSMigration)
	if err != nil {
		t.Fatal(err)
	}
	files[gradingFactsRLSMigration] = &fstest.MapFile{Data: body}
	var databaseErr *pgconn.PgError
	if err := run(ctx, cfg, files, io.Discard); !errors.As(err, &databaseErr) || databaseErr.Code != "23503" ||
		databaseErr.ConstraintName != "grading_evaluation_run_tenant_created_by_fkey" {
		t.Fatalf("cross-tenant historical attribution must stop migration: %v", err)
	}
	var latest string
	var forced, actorPreserved bool
	if err := conn.QueryRow(ctx, `SELECT (SELECT max(filename) FROM public.schema_migration),
 (SELECT relforcerowsecurity FROM pg_class WHERE oid='public.grading_evaluation_run'::regclass),
 EXISTS(SELECT FROM public.grading_evaluation_run r JOIN public.app_user u ON u.id=r.created_by
   WHERE r.run_key='invalid-legacy-actor' AND u.tenant_id<>r.tenant_id)`).Scan(&latest, &forced, &actorPreserved); err != nil ||
		latest != "000297_exam_material_tenant_rls.sql" || forced || !actorPreserved {
		t.Fatalf("unexpected state after rejected migration: latest=%q forced=%v actorPreserved=%v err=%v", latest, forced, actorPreserved, err)
	}
}

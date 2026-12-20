package main

import (
	_ "embed"
	"errors"
	"io"
	"testing"
	"testing/fstest"

	"edugrade-enterprise/services/api-gateway/migrations"
	"github.com/jackc/pgx/v5/pgconn"
)

//go:embed testdata/exam_question_rls_verify.sql
var examQuestionRLSVerify string

const (
	questionReferencesMigration = "000309_question_tenant_references.sql"
	examQuestionRLSMigration    = "000310_exam_question_tenant_rls.sql"
)

func TestMigratePostgresExamQuestionTenantRLS(t *testing.T) {
	seed, _ := scoringRunRLSFixture(t)
	// 两校都用 Q1 和同一个命令名。保存原始行，避免策略导致数据丢失时误判为已隔离。
	seed += `
CREATE TEMP TABLE exam_question_history ON COMMIT PRESERVE ROWS AS
SELECT f.n, f.tenant_id, f.exam_id, f.question_id, h.trial_id,
       to_jsonb(e) AS original_exam, to_jsonb(q) AS original_question
FROM pg_temp.grading_answer_rule_fixture f
JOIN pg_temp.scoring_run_history h USING(n, tenant_id, exam_id)
JOIN public.exam e ON e.tenant_id=f.tenant_id AND e.id=f.exam_id
JOIN public.question q ON q.tenant_id=f.tenant_id AND q.id=f.question_id;`
	testPostgresTenantRLSUpgrade(t, questionReferencesMigration, examQuestionRLSMigration, seed, examQuestionRLSVerify)
}

func TestMigratePostgresExamQuestionRejectsCrossTenantTrials(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	plan, err := readMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, item := range plan {
		if item.filename >= questionReferencesMigration {
			break
		}
		files[item.filename] = &fstest.MapFile{Data: []byte(item.sql)}
	}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatal(err)
	}
	seed, _ := scoringRunRLSFixture(t)
	if _, err := conn.Exec(ctx, seed); err != nil {
		t.Fatal(err)
	}

	// 各批最后一个外键分别遇到历史错绑。失败必须撤回该批前面的 DDL，且保留待核对的旧行。
	for _, tc := range []struct{ migration, previous, parent, first string }{
		{questionReferencesMigration, scoringRunRLSMigration, "question", "question_tenant_import_fkey"},
		{examQuestionRLSMigration, questionReferencesMigration, "exam", "exam_student_attendance_tenant_exam_fkey"},
	} {
		column := tc.parent + "_id"
		setReference := func(n int) {
			t.Helper()
			tag, err := conn.Exec(ctx, `UPDATE public.scoring_ai_trial t SET `+column+`=f.`+column+`
FROM pg_temp.scoring_run_history h CROSS JOIN pg_temp.grading_answer_rule_fixture f
WHERE h.n=1 AND f.n=$1 AND t.id=h.trial_id`, n)
			if err != nil || tag.RowsAffected() != 1 {
				t.Fatalf("set trial %s fixture: %v (%d rows)", column, err, tag.RowsAffected())
			}
		}
		setReference(2)
		body, err := migrations.Files.ReadFile(tc.migration)
		if err != nil {
			t.Fatal(err)
		}
		files[tc.migration] = &fstest.MapFile{Data: body}
		var foreignKey *pgconn.PgError
		if err := run(ctx, cfg, files, io.Discard); !errors.As(err, &foreignKey) || foreignKey.Code != "23503" ||
			foreignKey.ConstraintName != "scoring_ai_trial_tenant_"+tc.parent+"_fkey" {
			t.Fatalf("expected historical %s conflict, got %v", tc.parent, err)
		}
		var unchanged bool
		err = conn.QueryRow(ctx, `SELECT (SELECT max(filename) FROM public.schema_migration)=$1
 AND NOT EXISTS (SELECT FROM pg_constraint WHERE conname=$2)
 AND EXISTS (SELECT FROM pg_constraint WHERE conrelid='public.scoring_ai_trial'::regclass AND conname=$3 AND convalidated)
 AND NOT EXISTS (SELECT FROM pg_class WHERE oid IN ('public.exam'::regclass,'public.question'::regclass)
                 AND (relrowsecurity OR relforcerowsecurity))
 AND EXISTS (SELECT FROM public.scoring_ai_trial t
             JOIN pg_temp.scoring_run_history h ON h.trial_id=t.id AND h.n=1
             JOIN pg_temp.grading_answer_rule_fixture f ON t.`+column+`=f.`+column+` AND f.n=2)`,
			tc.previous, tc.first, "scoring_ai_trial_"+column+"_fkey").Scan(&unchanged)
		if err != nil || !unchanged {
			t.Fatalf("%s did not roll back cleanly: %v", tc.migration, err)
		}
		// 仅测试夹具知道真实归属。修正这一行后，原迁移应能从上次成功版本继续。
		setReference(1)
		if err := run(ctx, cfg, files, io.Discard); err != nil {
			t.Fatalf("retry %s: %v", tc.migration, err)
		}
	}
}

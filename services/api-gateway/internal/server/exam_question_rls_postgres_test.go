package server

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/exam"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

type examQuestionSource struct{ tenant, actor, exam, question, version string }

func TestExamQuestionTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	seed, err := os.ReadFile(filepath.Join("..", "..", "cmd", "db-migrate", "testdata", "question_assessment_material_rls_seed.sql"))
	if err != nil {
		t.Fatal(err)
	}
	// 每校一份草稿，第二校的考试挂在整场下。归档父场次也必须冻结题目和量规。
	ctx := t.Context()
	tx, err := admin.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, string(seed)+`
INSERT INTO public.academic_year(tenant_id,school_id,name,start_year,end_year,starts_at,ends_at)
SELECT tenant_id,school_id,'Parent year',2026,2027,'2026-09-01','2027-08-31'
FROM pg_temp.question_material_fixture WHERE n=2;
INSERT INTO public.grade_cohort(tenant_id,school_id,education_stage,entry_year,expected_graduation_year,name)
SELECT tenant_id,school_id,'junior',2026,2029,'Parent cohort'
FROM pg_temp.question_material_fixture WHERE n=2;
INSERT INTO public.grade(tenant_id,school_id,name,status,academic_year_id,grade_cohort_id)
SELECT f.tenant_id,f.school_id,'Parent grade','active',y.id,c.id
FROM pg_temp.question_material_fixture f JOIN public.academic_year y USING(tenant_id,school_id)
JOIN public.grade_cohort c USING(tenant_id,school_id) WHERE f.n=2;
INSERT INTO public.exam_session(tenant_id,school_id,grade_id,name,exam_type,grading_mode,publish_policy,created_by)
SELECT f.tenant_id,f.school_id,g.id,'Parent exam','quiz','human_review_required','manual_after_confirmation',f.actor_id
FROM pg_temp.question_material_fixture f JOIN public.grade g USING(tenant_id,school_id) WHERE f.n=2;
UPDATE public.exam e SET exam_session_id=s.id FROM pg_temp.question_material_fixture f
JOIN public.exam_session s USING(tenant_id,school_id) WHERE f.n=2 AND e.id=f.exam_id;`); err != nil {
		t.Fatal(err)
	}
	var schools [2]examQuestionSource
	for i := range schools {
		f := &schools[i]
		if err := tx.QueryRowContext(ctx, `SELECT tenant_id,actor_id,exam_id,question_id,version_id
FROM pg_temp.question_material_fixture WHERE n=$1`, i+1).Scan(&f.tenant, &f.actor, &f.exam, &f.question, &f.version); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	primary := panelRoleRLSPostgresDB(t, admin, dsn)
	worker := maintenanceRLSFixturePool(t, admin, dsn)
	// 不能用 JOIN 的总数代替两次独立读取，否则只有一张表开启隔离也会通过。
	check := func(pool *sql.DB, scope context.Context, first, second int) {
		t.Helper()
		for i, want := range []int{first, second} {
			var exams, questions int
			err := pool.QueryRowContext(scope, `SELECT
(SELECT count(*) FROM exam WHERE id=$1),
(SELECT count(*) FROM question WHERE id=$2)`, schools[i].exam, schools[i].question).Scan(&exams, &questions)
			if err != nil || exams != want || questions != want {
				t.Fatalf("school %d: exams=%d questions=%d want=%d err=%v", i, exams, questions, want, err)
			}
		}
	}
	for _, pool := range []*sql.DB{primary, worker} {
		check(pool, ctx, 0, 0)
		check(pool, db.WithTenant(ctx, schools[0].tenant), 1, 0)
		check(pool, db.WithTenant(ctx, schools[1].tenant), 0, 1)
		check(pool, db.WithTenant(ctx, auth.PlatformTenantID), 0, 0)
		check(pool, ctx, 0, 0)
	}
	maintenance := db.WithTenantMaintenance(ctx)
	check(worker, maintenance, 1, 1)
	check(worker, db.WithTenant(maintenance, schools[1].tenant), 0, 1)
	check(worker, ctx, 0, 0)
	assertExamQuestionWorkerScope(t, primary, worker, schools)
	for i, f := range schools {
		owner := db.WithTenant(ctx, f.tenant)
		write := func(query, id string, blocked bool) {
			t.Helper()
			result, err := primary.ExecContext(owner, query, id)
			if blocked {
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "55000" || !strings.Contains(pgErr.Message, "exam_archived") {
					t.Fatalf("school %d: expected archive rejection for %s, got %v", i, query, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				t.Fatalf("school %d: expected one visible row, got %d (%v)", i, n, err)
			}
		}
		const edit = `UPDATE question SET stem='Teacher edit' WHERE id=$1`
		const rubric = `UPDATE rubric_version SET content_hash=repeat('b',64) WHERE id=$1`
		write(edit, f.question, false)
		write(rubric, f.version, false)
		if i == 0 {
			write(`UPDATE exam SET archived_at=now() WHERE id=$1`, f.exam, false)
		} else {
			write(`UPDATE exam_session SET archived_at=now() WHERE id=(SELECT exam_session_id FROM exam WHERE id=$1)`, f.exam, false)
		}
		write(edit, f.question, true)
		write(rubric, f.version, true)
	}
}

// 在完整迁移的表上排队。第二校的父场次在领取前归档，另一校仍应领取并按该校身份结算。
// 两次解析返回不同的受管配置，触发过期路径，不实际调用模型。
func assertExamQuestionWorkerScope(t *testing.T, primary, worker *sql.DB, schools [2]examQuestionSource) {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
	defer stop()
	producer := paper.NewPostgresStore(primary)
	service := (&paper.DocumentImportService{}).WithModelResolver(func(context.Context, string) (*paper.DocumentModelConfig, error) {
		return &paper.DocumentModelConfig{ModelName: "initial"}, nil
	})
	jobs := paper.NewRubricDraftJobs(producer, exam.NewPostgresStore(primary), service, time.Minute)
	enqueue := func(f examQuestionSource) string {
		t.Helper()
		owner := db.WithTenant(ctx, f.tenant)
		questions, err := producer.ListQuestions(owner, f.tenant, f.exam)
		if err != nil || len(questions) != 1 || questions[0].ID != f.question {
			t.Fatalf("question list before enqueue: count=%d err=%v", len(questions), err)
		}
		scope := auth.AccessScope{TenantID: f.tenant, ActorID: f.actor, TenantWide: true}
		job, err := jobs.Create(owner, scope, f.exam, f.question, paper.CreateRubricDraftJobInput{
			RequestID:                    uuid.NewString(),
			QuestionMathRubricDraftInput: paper.QuestionMathRubricDraftInput{ExpectedQuestion: &questions[0]},
		})
		if err != nil || job.Status != "queued" {
			t.Fatalf("enqueue rubric suggestion: status=%q err=%v", job.Status, err)
		}
		return job.ID
	}
	archived, active := schools[1], schools[0]
	archivedJob, activeJob := enqueue(archived), enqueue(active)
	parent := func(archive bool) {
		t.Helper()
		result, err := primary.ExecContext(db.WithTenant(ctx, archived.tenant), `
UPDATE exam_session SET archived_at=CASE WHEN $1 THEN now() END
WHERE id=(SELECT exam_session_id FROM exam WHERE id=$2)`, archive, archived.exam)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			t.Fatalf("parent archive: rows=%d err=%v", n, err)
		}
	}
	parent(true)
	resolved := make(chan string, 4)
	replacement := (&paper.DocumentImportService{}).WithModelResolver(func(call context.Context, tenant string) (*paper.DocumentModelConfig, error) {
		scope, _ := db.TenantFromContext(call)
		if tenant != scope {
			scope = "mismatched owner"
		}
		select {
		case resolved <- scope:
		case <-call.Done():
			return nil, call.Err()
		}
		return &paper.DocumentModelConfig{ModelName: "replacement"}, nil
	})
	consumer := paper.NewRubricDraftJobs(paper.NewPostgresStore(worker), exam.NewPostgresStore(worker), replacement, time.Minute)
	done := make(chan struct{})
	failed := make(chan error, 1)
	workerCtx, cancelRun := context.WithCancel(ctx)
	go func() {
		defer close(done)
		consumer.Run(db.WithTenantMaintenance(workerCtx), func(err error) {
			select {
			case failed <- err:
			default:
			}
		})
	}()
	defer func() { cancelRun(); <-done }()
	select {
	case tenant := <-resolved:
		if tenant != active.tenant {
			t.Fatalf("worker resolved model for %q instead of active school", tenant)
		}
	case err := <-failed:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal("worker did not resolve the active school's model")
	}
	const snapshot = `SELECT j.status,t.status,t.attempt_count,j.execution_slot IS NULL
FROM question_rubric_draft_job j JOIN agent_worker_task t ON t.tenant_id=j.tenant_id AND t.source_id=j.id
WHERE j.id=$1 AND t.task_type='rubric_draft'`
	state := func(f examQuestionSource, id string) (string, string, int, bool) {
		t.Helper()
		var job, task string
		var attempts int
		var released bool
		if err := primary.QueryRowContext(db.WithTenant(ctx, f.tenant), snapshot, id).Scan(&job, &task, &attempts, &released); err != nil {
			t.Fatal(err)
		}
		return job, task, attempts, released
	}
	for {
		job, task, attempts, released := state(active, activeJob)
		if job == "stale" && task == "cancelled" && attempts == 1 && released {
			break
		}
		select {
		case err := <-failed:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatalf("worker did not settle both records: %s/%s attempts=%d released=%v", job, task, attempts, released)
		case <-time.After(25 * time.Millisecond):
		}
	}
	if job, task, attempts, released := state(archived, archivedJob); job != "queued" || task != "queued" || attempts != 0 || !released {
		t.Fatalf("archived task claimed: %s/%s attempts=%d released=%v", job, task, attempts, released)
	}
	// 先停工作者，再恢复夹具供下面的普通写入和归档断言使用。
	cancelRun()
	<-done
	parent(false)
}

package server

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestPostgresArbitrationReviewerConflictUpgrade(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for PostgreSQL arbitration migration testing")
	}
	database := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrationsThrough(t, database, "000243_audit_activity_filter.sql")
	e2eActivatePostgresDemoUsers(t, database, []string{"grader", "teacher", "tenant_admin"})
	fixture := seedBookmarkPostgresFixture(t, database)
	ctx := t.Context()
	sessionID, eligible := seedArbitrationReviewerConflictSession(t, database, fixture)

	const insertTask = `INSERT INTO arbitration_task (
  id,tenant_id,double_mark_session_id,exam_id,question_id,question_no,answer_segment_id,submission_id,anonymous_code,
  first_reviewer_id,second_reviewer_id,first_score,second_score,score_difference,status,assigned_to,allow_same_arbitrator,created_by
)
SELECT $1::uuid,tenant_id,id,exam_id,question_id,question_no,answer_segment_id,submission_id,anonymous_code,
  first_reviewer_id,second_reviewer_id,5,2,3,CASE WHEN $3::uuid IS NULL THEN 'pending' ELSE 'assigned' END,
  $3::uuid,$4,created_by FROM double_mark_session WHERE id=$2::uuid`
	legacyID := uuid.NewString()
	bookmarkExec(t, database, insertTask, legacyID, sessionID, fixture.grader, false)

	const migration = "000244_arbitration_reviewer_conflict.sql"
	source, err := os.ReadFile(filepath.Join("..", "..", "migrations", migration))
	if err != nil {
		t.Fatal(err)
	}
	// 升级遇到存量冲突时，必须同时保留原记录并回滚约束和迁移账本。
	assertArbitrationReviewerConflict(t, e2eApplyMigrationFile(ctx, database, migration, string(source)))
	assertArbitrationConflictMigrationState(t, database, migration, false)
	var priorAssignee string
	if err := database.QueryRowContext(ctx, `SELECT assigned_to::text FROM arbitration_task WHERE id=$1::uuid`, legacyID).Scan(&priorAssignee); err != nil || priorAssignee != fixture.grader {
		t.Fatalf("legacy assignment=%q, error=%v", priorAssignee, err)
	}
	bookmarkExec(t, database, `UPDATE arbitration_task SET assigned_to=NULL,status='pending' WHERE id=$1::uuid`, legacyID)
	if err := e2eApplyMigrationFile(ctx, database, migration, string(source)); err != nil {
		t.Fatal(err)
	}
	assertArbitrationConflictMigrationState(t, database, migration, true)

	// 使用运行角色直接改表，绕过 Go 层的申请和分派检查。
	for _, tt := range []struct {
		name      string
		assignee  any
		allowSame bool
		conflict  bool
	}{
		{name: "unassigned"},
		{name: "independent arbitrator", assignee: eligible},
		{name: "explicit permission for original reviewer", assignee: fixture.grader, allowSame: true},
		{name: "first reviewer conflict", assignee: fixture.grader, conflict: true},
		{name: "second reviewer conflict", assignee: fixture.other, conflict: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := executeArbitrationRuntimeSQL(t.Context(), database, fixture.tenant, insertTask, uuid.NewString(), sessionID, tt.assignee, tt.allowSame)
			if tt.conflict {
				assertArbitrationReviewerConflict(t, err)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
	const assignTask = `UPDATE arbitration_task SET assigned_to=$2::uuid,status='assigned' WHERE id=$1::uuid`
	assertArbitrationReviewerConflict(t, executeArbitrationRuntimeSQL(ctx, database, fixture.tenant, assignTask, legacyID, fixture.other))
	var stillUnassigned bool
	if err := database.QueryRowContext(ctx, `SELECT assigned_to IS NULL AND status='pending' FROM arbitration_task WHERE id=$1::uuid`, legacyID).Scan(&stillUnassigned); err != nil || !stillUnassigned {
		t.Fatalf("row changed after rejected update, unassigned=%t error=%v", stillUnassigned, err)
	}
	if err := executeArbitrationRuntimeSQL(ctx, database, fixture.tenant, assignTask, legacyID, eligible); err != nil {
		t.Fatal(err)
	}
}

func seedArbitrationReviewerConflictSession(t *testing.T, database *sql.DB, fixture bookmarkPostgresFixture) (string, string) {
	t.Helper()
	var eligible string
	if err := database.QueryRowContext(t.Context(), `SELECT id::text FROM app_user WHERE tenant_id=$1::uuid AND username='tenant_admin'`, fixture.tenant).Scan(&eligible); err != nil {
		t.Fatal(err)
	}
	firstTask, secondTask, sessionID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	bookmarkExec(t, database, `INSERT INTO review_task (
  id,tenant_id,exam_id,question_id,question_no,answer_segment_id,submission_id,anonymous_code,source,status,assigned_to,created_by,grade_round
)
SELECT mark.id,base.tenant_id,base.exam_id,base.question_id,base.question_no,base.answer_segment_id,base.submission_id,
  base.anonymous_code,'double_mark_required','assigned',mark.reviewer,base.created_by,mark.grade_round
FROM review_task base CROSS JOIN (VALUES ($2::uuid,$3::uuid,'first_mark'),($4::uuid,$5::uuid,'second_mark')) mark(id,reviewer,grade_round)
WHERE base.id=$1::uuid`, fixture.task, firstTask, fixture.grader, secondTask, fixture.other)
	bookmarkExec(t, database, `INSERT INTO double_mark_session (
  id,tenant_id,exam_id,question_id,question_no,answer_segment_id,submission_id,anonymous_code,
  first_review_task_id,second_review_task_id,first_reviewer_id,second_reviewer_id,threshold,resolution_strategy,status,created_by
)
SELECT $1::uuid,tenant_id,exam_id,question_id,question_no,answer_segment_id,submission_id,anonymous_code,
  id,$3::uuid,assigned_to,$4::uuid,1,'average','needs_arbitration',created_by
FROM review_task WHERE id=$2::uuid`, sessionID, firstTask, secondTask, fixture.other)
	return sessionID, eligible
}

func assertArbitrationReviewerConflict(t *testing.T, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "ck_arbitration_reviewer_conflict" {
		t.Fatalf("expected arbitration reviewer check violation, got %v", err)
	}
}

func assertArbitrationConflictMigrationState(t *testing.T, database *sql.DB, migration string, installed bool) {
	t.Helper()
	var entries, constraints, validated int
	if err := database.QueryRowContext(t.Context(), `SELECT
  (SELECT count(*) FROM edugrade_e2e_applied_migration WHERE name=$1),count(*),count(*) FILTER (WHERE convalidated)
FROM pg_constraint WHERE conrelid='arbitration_task'::regclass AND conname='ck_arbitration_reviewer_conflict'`, migration).Scan(&entries, &constraints, &validated); err != nil {
		t.Fatal(err)
	}
	if installed && (entries != 1 || constraints != 1 || validated != 1) || !installed && (entries != 0 || constraints != 0) {
		t.Fatalf("installed=%t, ledger=%d constraints=%d validated=%d", installed, entries, constraints, validated)
	}
}

func executeArbitrationRuntimeSQL(ctx context.Context, database *sql.DB, tenantID, query string, args ...any) error {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SET LOCAL ROLE edugrade_tenant_runtime`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('edugrade.tenant_id',$1,true)`, tenantID); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("runtime SQL must affect exactly one arbitration task")
	}
	return tx.Commit()
}

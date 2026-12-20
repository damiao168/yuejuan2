package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	database "edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/reviewannotation"
	"edugrade-enterprise/services/api-gateway/internal/scorerelease"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestReviewAnnotationTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for the review annotation RLS upgrade")
	}
	adminDB := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrationsThrough(t, adminDB, "000238_optional_mutation_outbox.sql")
	e2eActivatePostgresDemoUsers(t, adminDB, []string{"grader"})
	// 当前学校路由读取 000242 的日历列，旧结构只用直接夹具构造历史批注。
	legacy := seedBookmarkPostgresFixture(t, adminDB)
	ctx := t.Context()
	historical, err := reviewannotation.NewPostgresStore(adminDB).CreateAnnotation(ctx, legacy.tenant, legacy.task, legacy.grader, reviewannotation.CreateAnnotationInput{
		Type: reviewannotation.AnnotationNote, Content: "synthetic private note",
	})
	if err != nil {
		t.Fatalf("seed annotation before the RLS migration: %v", err)
	}
	e2eApplyPostgresMigrations(t, adminDB)

	runtimeDB := panelRoleRLSPostgresDB(t, adminDB, dsn)
	maintenanceDB := maintenanceRLSFixturePool(t, adminDB, dsn)
	assertReviewAnnotationRLS(t, runtimeDB, maintenanceDB, historical)
	assertReviewAnnotationUUIDFiltering(t, runtimeDB, historical)
	legacyRouter := e2ePostgresRouter(runtimeDB)
	graderToken := e2eLoginWithTenant(t, legacyRouter, "demo", "grader", "ChangeMe123!")
	list := e2eGetJSON(t, legacyRouter, "/api/v1/review-tasks/"+legacy.task+"/annotations", graderToken, http.StatusOK)["annotations"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["id"] != historical.ID {
		t.Fatalf("reviewer lost the historical annotation: %#v", list)
	}

	_, _, _, exam, answers, objects := seedReviewRepairFixture(t, adminDB)
	questionID := exam.QuestionIDs["single_choice"]
	taskID := seedReviewAnnotationTask(t, adminDB, exam, answers[0], questionID, legacy.grader)
	router := e2ePostgresRouterWithObjects(runtimeDB, objects)
	graderToken = e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	path := "/api/v1/review-tasks/" + taskID + "/annotations"
	// 同一发布任务同时存在私有和可见批注，学生只能得到已发布的那条。
	e2ePostJSON(t, router, http.MethodPost, path, graderToken, `{"type":"note","content":"synthetic unpublished note"}`, http.StatusCreated)
	created := e2ePostJSON(t, router, http.MethodPost, path, graderToken,
		`{"type":"note","content":"synthetic draft note","visibility":"student_after_publish"}`, http.StatusCreated)["annotation"].(map[string]any)
	annotationID := e2eString(t, created, "id")
	editPath := "/api/v1/review/annotations/" + annotationID
	updated := e2ePostJSON(t, router, http.MethodPut, editPath, graderToken,
		`{"type":"note","content":"synthetic published note","visibility":"student_after_publish","expected_revision":1}`, http.StatusOK)["annotation"].(map[string]any)
	if updated["revision"] != float64(2) {
		t.Fatalf("update did not advance the annotation revision: %#v", updated)
	}

	studentToken := reviewAnnotationStudentLogin(t, adminDB, router, exam.TenantID, answers[0].student)
	peerToken := reviewAnnotationStudentLogin(t, adminDB, router, exam.TenantID, answers[1].student)
	studentPath := "/api/v1/student/exams/" + exam.ExamID + "/questions/" + questionID + "/annotations"
	if before := e2eGetJSON(t, router, studentPath, studentToken, http.StatusOK)["annotations"].([]any); len(before) != 0 {
		t.Fatalf("student saw annotations before publication: %#v", before)
	}
	// 成绩夹具已生成并确认评分；关闭为批注新加的任务，让真实发布门禁继续检查其他条件。
	if _, err := adminDB.ExecContext(ctx, `UPDATE review_task SET status='completed' WHERE tenant_id=$1 AND id=$2`, exam.TenantID, taskID); err != nil {
		t.Fatal(err)
	}
	releaseService := scorerelease.NewService(scorerelease.NewPostgresStore(adminDB, nil))
	release, err := releaseService.Create(ctx, exam.TenantID, exam.ExamID, exam.AdminID, scorerelease.CreateInput{
		Reason: "synthetic review annotation publication", IdempotencyKey: "review-annotation-rls-release",
		VisibilityPolicy: scorerelease.VisibilityPolicy{ShowQuestionScores: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := releaseService.Publish(ctx, exam.TenantID, release.ID, exam.AdminID); err != nil {
		t.Fatal(err)
	}
	versionPath := studentPath + "?expected_release_id=" + release.ID
	visible := e2eGetJSON(t, router, versionPath, studentToken, http.StatusOK)["annotations"].([]any)
	if len(visible) != 1 || visible[0].(map[string]any)["id"] != annotationID || visible[0].(map[string]any)["content"] != "synthetic published note" {
		t.Fatalf("student did not see exactly their published annotation: %#v", visible)
	}
	if peer := e2eGetJSON(t, router, versionPath, peerToken, http.StatusOK)["annotations"].([]any); len(peer) != 0 {
		t.Fatalf("another student saw the annotation: %#v", peer)
	}

	// 完成任务后，阅卷人失去活动分派；使用租户管理员验证发布后的合法删除和审计投影。
	adminToken := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	e2eExpectStatus(t, router, http.MethodDelete, editPath, adminToken, `{"expected_revision":2}`, http.StatusNoContent)
	if after := e2eGetJSON(t, router, versionPath, studentToken, http.StatusOK)["annotations"].([]any); len(after) != 0 {
		t.Fatalf("student saw the deleted annotation: %#v", after)
	}
	// 删除是软删除；三次写入仍须投影到同一学校和考试，供学校管理员审计。
	var projected int
	err = runtimeDB.QueryRowContext(database.WithTenant(ctx, exam.TenantID), `
SELECT count(DISTINCT a.action) FROM audit_log a
JOIN audit_log_scope p ON p.tenant_id=a.tenant_id AND p.audit_id=a.id
WHERE a.tenant_id=$1 AND a.target_type='review_annotation' AND a.target_id=$2
  AND p.school_id=$3 AND p.exam_id=$4
  AND a.action IN ('review.annotation_created','review.annotation_updated','review.annotation_deleted')
`, exam.TenantID, annotationID, exam.SchoolID, exam.ExamID).Scan(&projected)
	if err != nil || projected != 3 {
		t.Fatalf("review annotation audit scope projection: actions=%d err=%v", projected, err)
	}
}

func seedReviewAnnotationTask(t *testing.T, db *sql.DB, exam story056AcceptanceFixture, answer repairAnswer, questionID, graderID string) string {
	t.Helper()
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `UPDATE app_user SET school_id=$1, teaching_subjects=ARRAY['physics']::text[] WHERE tenant_id=$2 AND id=$3`, exam.SchoolID, exam.TenantID, graderID); err != nil {
		t.Fatal(err)
	}
	var taskID string
	err := db.QueryRowContext(ctx, `
INSERT INTO review_task (
  tenant_id,exam_id,question_id,question_no,answer_segment_id,submission_id,
  anonymous_code,source,status,assigned_to,created_by
)
SELECT s.tenant_id,$2,s.question_id,s.question_no,s.id,s.submission_id,
       'ANON-ANNOTATION','manual_sample','assigned',$5,$6
FROM answer_segment s WHERE s.tenant_id=$1 AND s.submission_id=$3 AND s.question_id=$4
RETURNING id::text
`, exam.TenantID, exam.ExamID, answer.submission, questionID, graderID, exam.AdminID).Scan(&taskID)
	if err != nil {
		t.Fatalf("seed an assigned review task: %v", err)
	}
	return taskID
}

func reviewAnnotationStudentLogin(t *testing.T, db *sql.DB, router http.Handler, tenantID, studentID string) string {
	t.Helper()
	var schoolCode, studentNo string
	if err := db.QueryRowContext(t.Context(), `
SELECT sc.code,st.student_no FROM student st JOIN school sc ON sc.tenant_id=st.tenant_id AND sc.id=st.school_id
WHERE st.tenant_id=$1 AND st.id=$2
`, tenantID, studentID).Scan(&schoolCode, &studentNo); err != nil {
		t.Fatal(err)
	}
	return e2eLoginProvisionedStudent(t, router, schoolCode, studentNo, "SyntheticStudent123!")
}

func assertReviewAnnotationRLS(t *testing.T, runtimeDB, maintenanceDB *sql.DB, item reviewannotation.Annotation) {
	t.Helper()
	ctx := t.Context()
	var enabled, forced bool
	if err := runtimeDB.QueryRowContext(ctx, `SELECT relrowsecurity,relforcerowsecurity FROM pg_class WHERE oid='public.review_annotation'::regclass`).Scan(&enabled, &forced); err != nil || !enabled || !forced {
		t.Fatalf("review_annotation requires forced RLS: enabled=%t forced=%t err=%v", enabled, forced, err)
	}
	// 两个池各只有一个连接。读取后换成无作用域，验证复用不会保留上一次的权限。
	for _, scope := range []struct {
		name string
		pool *sql.DB
		ctx  context.Context
		want int
	}{
		{"own tenant", runtimeDB, database.WithTenant(ctx, item.TenantID), 1},
		{"unscoped", runtimeDB, ctx, 0},
		{"maintenance", maintenanceDB, database.WithTenantMaintenance(ctx), 1},
		{"maintenance pool reset", maintenanceDB, ctx, 0},
		{"platform tenant", runtimeDB, database.WithTenant(ctx, auth.PlatformTenantID), 0},
	} {
		var count int
		if err := scope.pool.QueryRowContext(scope.ctx, `SELECT count(*) FROM review_annotation WHERE id=$1`, item.ID).Scan(&count); err != nil || count != scope.want {
			t.Fatalf("%s annotation read: count=%d want=%d err=%v", scope.name, count, scope.want, err)
		}
		if scope.want != 0 {
			continue
		}
		for _, query := range []string{
			`UPDATE review_annotation SET content='foreign note' WHERE id=$1`,
			`DELETE FROM review_annotation WHERE id=$1`,
		} {
			result, err := scope.pool.ExecContext(scope.ctx, query, item.ID)
			if err != nil {
				t.Fatalf("%s annotation mutation: %v", scope.name, err)
			}
			if affected, err := result.RowsAffected(); err != nil || affected != 0 {
				t.Fatalf("%s annotation mutation: affected=%d err=%v", scope.name, affected, err)
			}
		}
		// 用有效的外键和默认的新 ID 验证写检查，排除约束冲突遮住隔离结果。
		_, err := scope.pool.ExecContext(scope.ctx, `
INSERT INTO review_annotation (
  tenant_id,review_task_id,answer_segment_id,submission_page_id,annotation_type,
  x,y,width,height,created_by,updated_by
) VALUES ($1,$2,$3,$4,'note',0,0,0,0,$5,$5)
`, item.TenantID, item.ReviewTaskID, item.AnswerSegmentID, item.SubmissionPageID, item.CreatedBy)
		requireReviewAnnotationWriteDenied(t, scope.name+" insert", err)
	}
	_, err := runtimeDB.ExecContext(database.WithTenant(ctx, item.TenantID),
		`UPDATE review_annotation SET tenant_id=$2 WHERE id=$1`, item.ID, auth.PlatformTenantID)
	requireReviewAnnotationWriteDenied(t, "tenant reassignment", err)
}

func assertReviewAnnotationUUIDFiltering(t *testing.T, runtimeDB *sql.DB, item reviewannotation.Annotation) {
	t.Helper()
	ctx := database.WithTenant(t.Context(), item.TenantID)
	store := reviewannotation.NewPostgresStore(runtimeDB)
	note := reviewannotation.CreateAnnotationInput{Type: reviewannotation.AnnotationNote, Content: "must never replace an existing note"}
	for _, ref := range []struct{ name, task, annotation string }{
		{"non-canonical", "{" + item.ReviewTaskID + "}", "{" + item.ID + "}"},
		{"invalid", "invalid-task", "invalid-annotation"},
	} {
		t.Run("UUID "+ref.name, func(t *testing.T) {
			if _, err := store.CreateAnnotation(ctx, item.TenantID, ref.task, item.CreatedBy, note); !errors.Is(err, reviewannotation.ErrNotFound) {
				t.Fatalf("create with non-matching task: %v", err)
			}
			if items, err := store.ListAnnotations(ctx, item.TenantID, ref.task); err != nil || len(items) != 0 {
				t.Fatalf("list with non-matching task: %#v, %v", items, err)
			}
			if _, err := store.GetAnnotation(ctx, item.TenantID, ref.annotation); !errors.Is(err, reviewannotation.ErrNotFound) {
				t.Fatalf("get with non-matching annotation: %v", err)
			}
			update := reviewannotation.UpdateAnnotationInput{Type: note.Type, Content: note.Content, ExpectedRevision: item.Revision}
			if _, err := store.UpdateAnnotation(ctx, item.TenantID, ref.annotation, item.CreatedBy, update); !errors.Is(err, reviewannotation.ErrNotFound) {
				t.Fatalf("update with non-matching annotation: %v", err)
			}
			if err := store.DeleteAnnotation(ctx, item.TenantID, ref.annotation, item.CreatedBy, item.Revision); !errors.Is(err, reviewannotation.ErrNotFound) {
				t.Fatalf("delete with non-matching annotation: %v", err)
			}
		})
	}
	items, err := store.ListAnnotations(ctx, item.TenantID, item.ReviewTaskID)
	if err != nil || len(items) != 1 || items[0].ID != item.ID || items[0].Revision != item.Revision || items[0].Content != item.Content {
		t.Fatalf("invalid aliases changed the original annotation: %#v, %v", items, err)
	}
}

func requireReviewAnnotationWriteDenied(t *testing.T, operation string, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("%s must be denied by row policy: %v", operation, err)
	}
}

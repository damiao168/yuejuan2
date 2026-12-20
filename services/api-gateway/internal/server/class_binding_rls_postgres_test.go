package server

import (
	"database/sql"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

func TestClassBindingTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin", "teacher"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	token := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	const suffix = "class-rls"
	f := e2eCreateStory056MutableTemplateFixture(t, admin, router, token, suffix, nil)
	t.Run("student access follows current class or own submission", func(t *testing.T) {
		// 单独使用一场草稿检查历史关系，避免伪造的答卷影响后续真实准备确认。
		exam := e2ePostJSON(t, router, http.MethodPost, "/api/v1/exams", token, story056JSON(t, map[string]any{
			"school_id": f.SchoolID, "name": "Synthetic binding history", "subject": "physics", "exam_type": "quiz",
			"total_score": 10, "grading_mode": "human_review_required", "publish_policy": "manual_after_confirmation", "class_ids": []string{f.ClassID},
		}), http.StatusCreated)["exam"].(map[string]any)
		student := e2eLoginProvisionedStudent(t, router, "story056-"+suffix, "S056-READY-"+suffix, "SyntheticStudent123!")
		history := f
		history.ExamID = e2eString(t, exam, "id")
		assertStudentClassBinding(t, runtime, router, history, student)
	})

	// 故意保留有效的旧任教行。同校同学科但没有任务的阅卷教师不能据此获得班级或考试权限。
	teacherID := e2eLookupUserID(t, admin, "demo", "teacher")
	bookmarkExec(t, admin, `UPDATE app_user SET school_id=$2,teaching_subjects=ARRAY['physics'] WHERE id=$1`, teacherID, f.SchoolID)
	bookmarkExec(t, admin, `INSERT INTO teacher_class(tenant_id,teacher_id,class_id) VALUES($1,$2,$3)`, f.TenantID, teacherID, f.ClassID)
	teacherToken := e2eLoginWithTenant(t, router, "demo", "teacher", e2ePassword)
	store := auth.NewPostgresStore(runtime)
	teacher, err := store.FindUserByLogin(t.Context(), "demo", "teacher")
	if err != nil {
		t.Fatal(err)
	}
	scope, err := store.ResolveAccessScope(t.Context(), teacher.User)
	if err != nil || !scope.AssignedOnly || scope.ManagesSchool(f.SchoolID) || scope.AllowsClass(f.ClassID) || scope.AllowsExam(f.ExamID) {
		t.Fatalf("legacy teacher binding expanded access: %+v err=%v", scope, err)
	}
	path := "/api/v1/exams/" + f.ExamID
	e2eExpectStatus(t, router, http.MethodGet, path, teacherToken, "", http.StatusForbidden)
	e2ePostJSON(t, router, http.MethodPost, path+"/readiness/confirm", token, `{}`, http.StatusOK)
	e2ePostJSON(t, router, http.MethodPost, path+"/start-collection", token, `{}`, http.StatusOK)

	// 单连接交替使用学校、平台和无租户作用域。验证正式确认保留了参加考试的学生和原班级。
	const counts = `SELECT (SELECT count(*) FROM exam_class WHERE exam_id=$1 AND class_id=$2 AND deleted_at IS NULL),
 (SELECT count(*) FROM teacher_class WHERE teacher_id=$3 AND class_id=$2 AND deleted_at IS NULL),
 (SELECT count(*) FROM exam_candidate_snapshot WHERE exam_id=$1 AND class_id_snapshot=$2 AND student_id=$4)`
	for _, tenant := range []string{f.TenantID, auth.PlatformTenantID, "", f.TenantID, ""} {
		var got, want [3]int
		if tenant == f.TenantID {
			want = [3]int{1, 1, 1}
		}
		err := runtime.QueryRowContext(db.WithTenant(t.Context(), tenant), counts, f.ExamID, f.ClassID, teacherID, f.StudentIDs[0]).Scan(&got[0], &got[1], &got[2])
		if err != nil || got != want {
			t.Fatalf("class bindings for scope %q: got %v want %v err=%v", tenant, got, want, err)
		}
	}
}

func assertStudentClassBinding(t *testing.T, runtime *sql.DB, router http.Handler, f story056AcceptanceFixture, studentToken string) {
	t.Helper()
	ctx := db.WithTenant(t.Context(), f.TenantID)
	student := f.StudentIDs[0]
	path := "/api/v1/students/" + student + "/exams/" + f.ExamID + "/grade"
	// 旧作用域可能携带 PostgreSQL 可解析的其他写法。仅原来能匹配的规范值可以投影学生关系。
	store := auth.NewPostgresStore(runtime)
	for _, id := range []string{student, "", "invalid", " " + student, strings.ToUpper(student), strings.ReplaceAll(student, "-", "")} {
		scope := auth.AccessScope{TenantID: f.TenantID, StudentID: id}
		boundary, err := store.ResolveResourceBoundary(ctx, scope, "exam", f.ExamID)
		want := ""
		if id == student {
			want = student
		}
		if err != nil || boundary.StudentID != want || boundary.SchoolID != f.SchoolID || len(boundary.ClassIDs) != 1 || boundary.ClassIDs[0] != f.ClassID {
			t.Fatalf("student scope %q: got %+v want student %q err=%v", id, boundary, want, err)
		}
	}

	// 本场尚未发布。通过考试边界后由成绩处理器返回 404；只有失去关系时才应在授权层返回 403。
	check := func(status int, code string) {
		t.Helper()
		response := e2eExpectStatus(t, router, http.MethodGet, path, studentToken, "", status)
		if got := response.Header().Get(httpx.ErrorCodeHeader); got != code {
			t.Fatalf("student grade error: got %q want %q", got, code)
		}
	}
	change := func(query string, args ...any) {
		t.Helper()
		result, err := runtime.ExecContext(ctx, query, args...)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			t.Fatalf("changed %d rows, want 1: %v", n, err)
		}
	}
	check(http.StatusNotFound, "score_resource_not_found")
	change(`UPDATE exam_class SET deleted_at=now() WHERE exam_id=$1 AND class_id=$2`, f.ExamID, f.ClassID)
	check(http.StatusForbidden, "access_scope_forbidden")
	change(`INSERT INTO submission(tenant_id,exam_id,student_id,source_type,status,collected_by)
VALUES ($1,$2,$3,'manual_import','created',$4)`, f.TenantID, f.ExamID, student, f.AdminID)
	check(http.StatusNotFound, "score_resource_not_found")
	change(`UPDATE submission SET deleted_at=now() WHERE exam_id=$1 AND student_id=$2`, f.ExamID, student)
	check(http.StatusForbidden, "access_scope_forbidden")
}

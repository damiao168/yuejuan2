package server

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

func TestExamStudentAttendanceTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	token := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	session := createExamBlueprintSession(t, router, token)
	tenant, school, actor := e2eString(t, session, "tenant_id"), e2eString(t, session, "school_id"), e2eString(t, session, "created_by")
	examID := e2eString(t, session["exams"].([]any)[0].(map[string]any), "id")
	ctx := t.Context()

	// 考试先建，两个停用学生没有冻结名册；其中一人只靠软删除出勤行保留历史引用。
	createInactiveStudent := func(number string) string {
		t.Helper()
		var id string
		err := admin.QueryRowContext(ctx, `
INSERT INTO student (tenant_id, school_id, class_id, student_no, name, status)
SELECT tenant_id, $2, class_id, $4, 'Synthetic inactive student', 'inactive'
FROM exam_class WHERE tenant_id=$1 AND exam_id=$3 AND deleted_at IS NULL
RETURNING id::text`, tenant, school, examID, number).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	historical := createInactiveStudent("ATTENDANCE-HISTORY")
	unused := createInactiveStudent("ATTENDANCE-UNUSED")
	bookmarkExec(t, admin, `
INSERT INTO exam_student_attendance (tenant_id, exam_id, student_id, status, reason, marked_by, deleted_at)
VALUES ($1,$2,$3,'absent','Synthetic historical attendance',$4,now())`, tenant, examID, historical, actor)

	// 若业务检查漏读出勤，探针在学生外键检查前失败，避免外键返回同一个冲突而掩盖回归。
	bookmarkExec(t, admin, `
CREATE FUNCTION test_fail_historical_student_delete() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'attendance reference must be rejected before deleting the student';
END $$;
CREATE TRIGGER test_historical_student_delete BEFORE DELETE ON student
FOR EACH ROW WHEN (OLD.student_no='ATTENDANCE-HISTORY') EXECUTE FUNCTION test_fail_historical_student_delete()`)
	failed := e2eExpectStatus(t, router, http.MethodDelete, "/api/v1/students/"+historical, token, "", http.StatusConflict,
		map[string]string{"Idempotency-Key": "delete-student-with-attendance"})
	if code := failed.Header().Get(httpx.ErrorCodeHeader); code != "student_in_use" {
		t.Fatalf("unexpected refusal for historical attendance: %q", code)
	}
	deleted := e2ePostJSON(t, router, http.MethodDelete, "/api/v1/students/"+unused, token, "", http.StatusOK,
		map[string]string{"Idempotency-Key": "delete-unused-attendance-student"})
	if deleted["deleted"] != true || deleted["student_id"] != unused {
		t.Fatalf("expected unused student to be deleted: %#v", deleted)
	}

	for _, scope := range []string{"", tenant, auth.PlatformTenantID, tenant, ""} {
		want := 0
		if scope == tenant {
			want = 1
		}
		var count int
		err := runtime.QueryRowContext(db.WithTenant(ctx, scope), `
SELECT count(*) FROM exam_student_attendance WHERE student_id=$1 AND deleted_at IS NOT NULL`, historical).Scan(&count)
		if err != nil || count != want {
			t.Fatalf("wrong historical attendance visibility for %q: rows=%d want=%d err=%v", scope, count, want, err)
		}
	}
}

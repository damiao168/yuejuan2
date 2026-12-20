package server

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
)

func TestGradeClassTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin", "school_admin"})
	e2eActivatePostgresUsers(t, admin, "platform", []string{"platform_admin"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	maintenance := maintenanceRLSFixturePool(t, admin, dsn)
	router := e2ePostgresRLSRouter(runtime, maintenance)
	manager := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	platform := e2eLoginWithTenant(t, router, "platform", "platform_admin", e2ePassword)
	const otherCode = "grade-class-rls-other"
	e2eExpectStatus(t, router, http.MethodPost, "/api/v1/tenants", platform,
		`{"name":"Synthetic other tenant","code":"grade-class-rls-other","admin_username":"other_manager",
		  "admin_display_name":"Synthetic manager","admin_password":"SyntheticAdmin123!"}`, http.StatusCreated)
	otherManager := e2eLoginWithTenant(t, router, otherCode, "other_manager", "SyntheticAdmin123!")
	otherSchools := e2eGetJSON(t, router, "/api/v1/schools", otherManager, http.StatusOK)["schools"].([]any)
	if len(otherSchools) != 1 {
		t.Fatalf("provisioned tenant has %d schools, want one", len(otherSchools))
	}

	createSchool := func(code string) map[string]any {
		t.Helper()
		return e2ePostJSON(t, router, http.MethodPost, "/api/v1/schools", manager,
			story056JSON(t, map[string]string{"name": "Synthetic school", "code": code}), http.StatusCreated)["school"].(map[string]any)
	}
	type fixture struct {
		tenant, school, grade, class string
	}
	create := func(token string, school map[string]any) fixture {
		t.Helper()
		f := fixture{tenant: e2eString(t, school, "tenant_id"), school: e2eString(t, school, "id")}
		grade := e2ePostJSON(t, router, http.MethodPost, "/api/v1/grades", token, story056JSON(t, map[string]any{
			"school_id": f.school, "name": "Synthetic grade", "education_stage": "junior", "level_no": 7,
		}), http.StatusCreated)["grade"].(map[string]any)
		f.grade = e2eString(t, grade, "id")
		class := e2ePostJSON(t, router, http.MethodPost, "/api/v1/classes", token, story056JSON(t, map[string]string{
			"school_id": f.school, "grade_id": f.grade, "name": "Synthetic class", "code": "same-code",
		}), http.StatusCreated)["class"].(map[string]any)
		f.class = e2eString(t, class, "id")
		if class["academic_year_id"] != grade["academic_year_id"] || class["grade_cohort_id"] != grade["grade_cohort_id"] {
			t.Fatalf("class lost grade references: grade=%v class=%v", grade, class)
		}
		return f
	}
	school := createSchool("grade-class-rls-own")
	e2eBindPostgresSchoolAdmin(t, admin, "school_admin", e2eString(t, school, "id"))
	schoolAdmin := e2eLoginWithTenant(t, router, "demo", "school_admin", e2ePassword)
	first := create(schoolAdmin, school)
	second := create(otherManager, otherSchools[0].(map[string]any))
	neighbor := create(manager, createSchool("grade-class-rls-neighbor"))

	// 只按对象 ID 查两组行，避免路由本身的租户条件掩盖策略缺失。每个池都只有一条连接。
	const visible = `SELECT EXISTS(SELECT FROM grade WHERE id=$1),EXISTS(SELECT FROM school_class WHERE id=$2),
 EXISTS(SELECT FROM grade WHERE id=$3),EXISTS(SELECT FROM school_class WHERE id=$4)`
	args := []any{first.grade, first.class, second.grade, second.class}
	assertRows := func(pool *sql.DB, ctx context.Context, a, b bool) {
		t.Helper()
		var got [4]bool
		want := [4]bool{a, a, b, b}
		if err := pool.QueryRowContext(ctx, visible, args...).Scan(&got[0], &got[1], &got[2], &got[3]); err != nil || got != want {
			t.Fatalf("grade and class visibility: got=%v want=%v err=%v", got, want, err)
		}
	}
	for _, tenant := range []string{first.tenant, second.tenant, auth.PlatformTenantID, "", first.tenant} {
		assertRows(runtime, db.WithTenant(t.Context(), tenant), tenant == first.tenant, tenant == second.tenant)
	}
	global := db.WithTenantMaintenance(t.Context())
	var rejected int
	if err := runtime.QueryRowContext(global, "SELECT 1").Scan(&rejected); err == nil {
		t.Fatal("business pool accepted a maintenance context")
	}
	assertRows(maintenance, global, true, true)
	assertRows(maintenance, t.Context(), false, false)

	// 邻校与当前学校共用租户，列表和对象写入还须通过学校边界。
	for _, item := range []struct{ resource, own, foreign string }{
		{"grades", first.grade, neighbor.grade}, {"classes", first.class, neighbor.class},
	} {
		path := "/api/v1/" + item.resource
		rows := e2eGetJSON(t, router, path, schoolAdmin, http.StatusOK)[item.resource].([]any)
		if len(rows) != 1 || rows[0].(map[string]any)["id"] != item.own {
			t.Fatalf("unexpected school %s: %v", item.resource, rows)
		}
		e2eExpectStatus(t, router, http.MethodPatch, path+"/"+item.foreign, schoolAdmin, `{"name":"Denied"}`, http.StatusForbidden)
		e2eExpectStatus(t, router, http.MethodDelete, path+"/"+item.foreign, schoolAdmin, "", http.StatusForbidden)
		e2eExpectStatus(t, router, http.MethodPatch, path+"/"+item.own, schoolAdmin, `{"name":"Updated"}`, http.StatusOK)
	}
	e2eExpectStatus(t, router, http.MethodDelete, "/api/v1/grades/"+first.grade, schoolAdmin, "", http.StatusConflict)
	e2eExpectStatus(t, router, http.MethodDelete, "/api/v1/classes/"+first.class, schoolAdmin, "", http.StatusNoContent)
	e2eExpectStatus(t, router, http.MethodDelete, "/api/v1/grades/"+first.grade, schoolAdmin, "", http.StatusNoContent)

	// 软删后仍能归属历史审计，当前列表则隐藏旧行。使用同一运行池核对，不能借管理连接绕过策略。
	for _, resource := range []string{"grades", "classes"} {
		rows := e2eGetJSON(t, router, "/api/v1/"+resource, schoolAdmin, http.StatusOK)[resource].([]any)
		if len(rows) != 0 {
			t.Fatalf("school still lists %s after deletion: %v", resource, rows)
		}
	}
	ctx := db.WithTenant(t.Context(), first.tenant)
	assertRows(runtime, ctx, true, false)
	var grades, classes int
	err := runtime.QueryRowContext(ctx, `
SELECT count(*) FILTER (WHERE a.action='org.grade_deleted' AND a.target_id=$1),
       count(*) FILTER (WHERE a.action='org.class_deleted' AND a.target_id=$2)
FROM audit_log a JOIN audit_log_scope s ON s.tenant_id=a.tenant_id AND s.audit_id=a.id
WHERE s.school_id=$3`, first.grade, first.class, first.school).Scan(&grades, &classes)
	if err != nil || grades != 1 || classes != 1 {
		t.Fatalf("deleted grade/class audits lost school scope: grades=%d classes=%d err=%v", grades, classes, err)
	}
}

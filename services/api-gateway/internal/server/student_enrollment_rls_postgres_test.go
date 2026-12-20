package server

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

func TestStudentEnrollmentTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	e2eActivatePostgresUsers(t, admin, "platform", []string{"platform_admin"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	demo := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	platform := e2eLoginWithTenant(t, router, "platform", "platform_admin", "ChangeMe123!")

	const tenantCode = "enrollment-rls-school"
	e2eExpectStatus(t, router, http.MethodPost, "/api/v1/tenants", platform,
		`{"name":"Synthetic enrollment school","code":"enrollment-rls-school","admin_username":"enrollment_admin",
		  "admin_display_name":"Synthetic enrollment manager","admin_password":"SyntheticAdmin123!"}`, http.StatusCreated)
	other := e2eLoginWithTenant(t, router, tenantCode, "enrollment_admin", "SyntheticAdmin123!")
	created := e2ePostJSON(t, router, http.MethodPost, "/api/v1/schools", demo, `{"name":"Synthetic demo school","code":"enrollment-rls-demo"}`,
		http.StatusCreated)["school"].(map[string]any)
	otherSchools := e2eGetJSON(t, router, "/api/v1/schools", other, http.StatusOK)["schools"].([]any)
	if len(otherSchools) != 1 {
		t.Fatalf("expected a single provisioned school: %#v", otherSchools)
	}

	// 刻意把当前学年设到下一自然年。只有能看到 is_current 记录的连接才能返回这个值。
	ctx := t.Context()
	year := time.Now().UTC().Year() + 1
	type fixture struct {
		token, tenantID, schoolID, yearID, cohortID, studentID, classID, targetClassID, examID string
	}
	prepare := func(token string, school map[string]any) fixture {
		t.Helper()
		f := fixture{token: token, tenantID: e2eString(t, school, "tenant_id"), schoolID: e2eString(t, school, "id")}
		if err := admin.QueryRowContext(ctx, `
INSERT INTO academic_year (tenant_id,school_id,name,start_year,end_year,starts_at,ends_at,is_current)
VALUES ($1,$2,'Synthetic explicit year',$3::integer,$3::integer+1,make_date($3::integer,9,1),make_date($3::integer+1,8,31),true)
RETURNING id::text`, f.tenantID, f.schoolID, year).Scan(&f.yearID); err != nil {
			t.Fatal(err)
		}
		ownSchools := e2eGetJSON(t, router, "/api/v1/schools", token, http.StatusOK)["schools"].([]any)
		foundCurrent := false
		for _, raw := range ownSchools {
			item := raw.(map[string]any)
			if item["id"] == f.schoolID {
				foundCurrent = item["current_academic_year_start"] == float64(year)
			}
		}
		if !foundCurrent {
			t.Fatalf("school list lost its explicitly configured year: %#v", ownSchools)
		}
		years := e2eGetJSON(t, router, "/api/v1/academic-years?school_id="+f.schoolID, token, http.StatusOK)["academic_years"].([]any)
		if len(years) != 1 || years[0].(map[string]any)["is_current"] != true || years[0].(map[string]any)["id"] != f.yearID {
			t.Fatalf("year listing lost the current row: %#v", years)
		}
		grade := e2ePostJSON(t, router, http.MethodPost, "/api/v1/grades", token, fmt.Sprintf(
			`{"school_id":%q,"name":"Synthetic grade","education_stage":"senior","entry_year":%d,"level_no":10}`, f.schoolID, year),
			http.StatusCreated)["grade"].(map[string]any)
		if grade["academic_year_id"] != f.yearID || grade["entry_year"] != float64(year) {
			t.Fatalf("grade did not use the configured year: %#v", grade)
		}
		f.cohortID = e2eString(t, grade, "grade_cohort_id")
		cohorts := e2eGetJSON(t, router, "/api/v1/grade-cohorts?school_id="+f.schoolID, token, http.StatusOK)["grade_cohorts"].([]any)
		if len(cohorts) != 1 || cohorts[0].(map[string]any)["id"] != f.cohortID {
			t.Fatalf("cohort listing lost this grade: %#v", cohorts)
		}
		addClass := func(code, name string) string {
			t.Helper()
			row := e2ePostJSON(t, router, http.MethodPost, "/api/v1/classes", token, story056JSON(t, map[string]string{
				"school_id": f.schoolID, "grade_id": e2eString(t, grade, "id"), "name": name, "code": code,
			}), http.StatusCreated)["class"].(map[string]any)
			return e2eString(t, row, "id")
		}
		f.classID, f.targetClassID = addClass("original", "Synthetic original class"), addClass("target", "Synthetic transfer class")
		student := e2ePostJSON(t, router, http.MethodPost, "/api/v1/students", token, story056JSON(t, map[string]string{
			"school_id": f.schoolID, "class_id": f.classID, "student_no": "SYNTHETIC-1", "name": "Synthetic enrolled student",
			"password": "SyntheticStudent123!", "password_confirm": "SyntheticStudent123!",
		}), http.StatusCreated)["student"].(map[string]any)
		f.studentID = e2eString(t, student, "id")
		exam := e2ePostJSON(t, router, http.MethodPost, "/api/v1/exams", token, story056JSON(t, map[string]any{
			"school_id": f.schoolID, "name": "Synthetic enrollment exam", "subject": "physics", "exam_type": "quiz", "total_score": 5,
			"grading_mode": "human_review_required", "publish_policy": "manual_after_confirmation", "class_ids": []string{f.classID},
		}), http.StatusCreated)["exam"].(map[string]any)
		f.examID = e2eString(t, exam, "id")
		return f
	}
	first := prepare(demo, created)
	second := prepare(other, otherSchools[0].(map[string]any))
	e2eExpectStatus(t, router, http.MethodGet, "/api/v1/academic-years?school_id="+first.schoolID, other, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodGet, "/api/v1/students/"+first.studentID+"/enrollments", other, "", http.StatusNotFound)
	e2eExpectStatus(t, router, http.MethodPut, "/api/v1/students/"+first.studentID+"/enrollment", other,
		story056JSON(t, map[string]string{"class_id": second.targetClassID}), http.StatusNotFound)

	// 转班要同时保留原学籍和考试创建时的名册，两个租户执行同一条正式写入路径。
	for _, f := range []fixture{first, second} {
		studentPath := "/api/v1/students/" + f.studentID
		date := fmt.Sprintf("%d-09-02", year)
		rejected := story056JSON(t, map[string]string{"class_id": f.targetClassID, "start_date": fmt.Sprintf("%d-08-31", year)})
		e2eExpectStatus(t, router, http.MethodPut, studentPath+"/enrollment", f.token, rejected, http.StatusBadRequest)
		e2eExpectStatus(t, router, http.MethodPut, studentPath+"/enrollment", f.token,
			story056JSON(t, map[string]string{"class_id": f.targetClassID, "start_date": date}), http.StatusOK)
		history := e2eGetJSON(t, router, studentPath+"/enrollments", f.token, http.StatusOK)["enrollments"].([]any)
		if len(history) != 2 {
			t.Fatalf("transfer lost the enrollment history: %#v", history)
		}
		active, transferred := history[0].(map[string]any), history[1].(map[string]any)
		if active["status"] != "enrolled" || active["class_id"] != f.targetClassID || transferred["status"] != "transferred" ||
			transferred["class_id"] != f.classID || transferred["end_date"] != date {
			t.Fatalf("transfer did not retain both enrollment states: %#v", history)
		}
		roster := e2eGetJSON(t, router, "/api/v1/exams/"+f.examID+"/roster", f.token, http.StatusOK)["roster"].(map[string]any)["entries"].([]any)
		if len(roster) != 1 || roster[0].(map[string]any)["student_id"] != f.studentID || roster[0].(map[string]any)["class_id"] != f.classID {
			t.Fatalf("candidate snapshot did not retain the original enrollment: %#v", roster)
		}
	}
	report := e2eExpectStatus(t, router, http.MethodGet, "/api/v1/exams/"+first.examID+"/grades/export/report", demo, "", http.StatusOK)
	if body := report.Body.String(); !strings.Contains(body, fmt.Sprintf("%d级", year)) || !strings.Contains(body, "Synthetic original class") {
		t.Fatalf("score report lost the frozen class or cohort: %q", body)
	}

	const visible = `
SELECT (SELECT count(*) FROM academic_year WHERE id IN ($1,$2))
     + (SELECT count(*) FROM grade_cohort WHERE id IN ($3,$4))
     + (SELECT count(*) FROM student_enrollment WHERE student_id IN ($5,$6))`
	args := []any{first.yearID, second.yearID, first.cohortID, second.cohortID, first.studentID, second.studentID}
	for _, scope := range []struct {
		tenant string
		count  int
	}{{first.tenantID, 4}, {second.tenantID, 4}, {"", 0}} {
		var count int
		if err := runtime.QueryRowContext(db.WithTenant(ctx, scope.tenant), visible, args...).Scan(&count); err != nil || count != scope.count {
			t.Fatalf("unexpected visibility for tenant %q: count=%d want=%d err=%v", scope.tenant, count, scope.count, err)
		}
	}
}

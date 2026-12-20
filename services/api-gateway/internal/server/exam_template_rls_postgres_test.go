package server

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/exam"
	"github.com/google/uuid"
)

func TestExamTemplateTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	gateway := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(gateway)
	token := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")

	var tenant string
	if err := admin.QueryRowContext(t.Context(), `SELECT id::text FROM tenant WHERE code='demo'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	foreignTenant, platformSchool := uuid.NewString(), uuid.NewString()
	bookmarkExec(t, admin, `INSERT INTO tenant(id,tenant_id,code,name,status) VALUES($1::uuid,$1::uuid,$2,'Synthetic template tenant','active')`, foreignTenant, foreignTenant)
	bookmarkExec(t, admin, `INSERT INTO school(id,tenant_id,code,name,status) VALUES($1::uuid,$2::uuid,$3,'Synthetic platform school','active')`, platformSchool, auth.PlatformTenantID, platformSchool)
	own, foreign, private, expired := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	bookmarkExec(t, admin, `
INSERT INTO exam_template(id,tenant_id,school_id,code,name,education_stage,valid_to) VALUES
($1,$5,NULL,'synthetic-own','Synthetic own template','junior',NULL),
($2,$6,NULL,'synthetic-foreign','Synthetic foreign template','junior',NULL),
($3,$7,$8,'synthetic-private','Synthetic platform school template','junior',NULL),
($4,$7,NULL,'synthetic-expired','Synthetic expired platform template','junior',CURRENT_DATE-1)`,
		own, foreign, private, expired, tenant, foreignTenant, auth.PlatformTenantID, platformSchool)

	const standard = "00000000-0000-0000-0000-000000000602"
	result := e2eGetJSON(t, router, "/api/v1/exam-templates?education_stage=junior", token, http.StatusOK)
	templates := make(map[string]map[string]any)
	for _, item := range result["exam_templates"].([]any) {
		template := item.(map[string]any)
		templates[e2eString(t, template, "id")] = template
	}
	if templates[own] == nil || templates[standard] == nil || templates[foreign] != nil || templates[private] != nil || templates[expired] != nil {
		t.Fatalf("unexpected template list: %+v", templates)
	}
	subjects, ok := templates[standard]["subjects"].([]any)
	if !ok || len(subjects) != 3 {
		t.Fatalf("platform template lost its subjects: %#v", templates[standard])
	}
	for _, item := range subjects {
		subject := item.(map[string]any)
		if sections, ok := subject["sections"].([]any); !ok || len(sections) == 0 {
			t.Fatalf("platform template lost its sections: %#v", subject)
		}
	}

	// 正式列表之后创建场次。模板在创建事务里重新核对，已被隐藏的模板 ID 也不能直接使用。
	post := func(path string, value map[string]any, field string) string {
		t.Helper()
		result := e2ePostJSON(t, router, http.MethodPost, path, token, story056JSON(t, value), http.StatusCreated)
		return e2eString(t, result[field].(map[string]any), "id")
	}
	school := post("/api/v1/schools", map[string]any{"name": "Synthetic template school", "code": "exam-template-rls"}, "school")
	grade := post("/api/v1/grades", map[string]any{"school_id": school, "name": "Synthetic grade", "level_no": 8}, "grade")
	class := post("/api/v1/classes", map[string]any{"school_id": school, "grade_id": grade, "name": "Synthetic class", "code": "exam-template-rls"}, "class")
	input := exam.CreateSessionInput{
		CreationMode: "template", TemplateID: standard, SchoolID: school, GradeID: grade,
		Name: "Synthetic template session", ExamType: "quiz", GradingMode: "human_review_required",
		PublishPolicy: "manual_after_confirmation", ClassIDs: []string{class},
		Subjects: []exam.SessionSubjectInput{{Subject: "mathematics", TotalScore: 10, DurationMinutes: 30,
			Sections: []exam.BlueprintSectionInput{{Title: "Short answers", QuestionType: "short_answer", QuestionCount: 2, ScorePerQuestion: 5}},
		}},
	}
	send := func(key string, want int) map[string]any {
		t.Helper()
		return e2ePostJSON(t, router, http.MethodPost, "/api/v1/exam-sessions", token, story056JSON(t, input), want,
			map[string]string{"Idempotency-Key": key})
	}
	const command = "adopt-shared-template"
	session := send(command, http.StatusCreated)["exam_session"].(map[string]any)
	if session["template_id"] != standard || session["template_version"] != float64(1) {
		t.Fatalf("platform template version was not recorded: %#v", session)
	}
	assertExamSessionReportTenantRoutes(t, gateway, router, token, command, session, tenant, foreignTenant)
	input.TemplateID = foreign
	const rejected = "deny-foreign-template"
	send(rejected, http.StatusBadRequest)
	// 用真实 ServeMux 生成传输回执。没有场次业务记录时，恢复必须从带方法的路由取回原拒绝。
	recovery := func(key string) map[string]any {
		t.Helper()
		return e2eGetJSON(t, router, "/api/v1/exam-sessions/commands/"+key, token, http.StatusOK)["command"].(map[string]any)
	}
	if out := recovery(rejected); out["status"] != "rejected" || out["http_status"] != float64(http.StatusBadRequest) {
		t.Fatalf("exam session route receipt did not recover rejection: %#v", out)
	}
	for _, key := range []string{rejected, command} {
		bookmarkExec(t, admin, `INSERT INTO idempotency_record(tenant_id,actor_id,method,route,idempotency_key,request_hash,expires_at)
SELECT tenant_id,actor_id,method,$3,idempotency_key,repeat('c',64),expires_at FROM idempotency_record
WHERE tenant_id=$1 AND idempotency_key=$2 AND method='POST' AND route=$4`,
			tenant, key, exam.LegacyExamSessionCommandRoute, exam.ExamSessionCommandRoute)
	}
	if out := recovery(rejected); out["status"] != "unknown" || out["error_code"] != "ambiguous_command_identity" {
		t.Fatalf("two transport routes were treated as a single rejection: %#v", out)
	}
	if out := recovery(command); out["status"] != "succeeded" || out["exam_session"].(map[string]any)["id"] != session["id"] {
		t.Fatalf("ambiguous transport receipts obscured the committed session: %#v", out)
	}
	input.TemplateID = standard
	restored := recovery(command)["exam_session"].(map[string]any)
	child := restored["exams"].([]any)[0].(map[string]any)
	if child["exam_session_id"] != session["id"] || child["exam_session_name"] != session["name"] ||
		child["exam_session_grade_id"] != grade {
		t.Fatalf("recovery lost the parent session: %#v", child)
	}
	if replay := send(command, http.StatusCreated)["exam_session"].(map[string]any); replay["id"] != session["id"] {
		t.Fatal("completed command failed to replay the original session")
	}
	// 已持有成功的传输回执也不能掩盖业务侧的复核状态。
	bookmarkExec(t, admin, "UPDATE exam_session SET command_status='needs_review' WHERE tenant_id=$1 AND id=$2", tenant, session["id"])
	if out := recovery(command); out["status"] != "unknown" || out["error_code"] != "exam_session_needs_review" || out["exam_session"] != nil {
		t.Fatalf("session pending review was disclosed: %#v", out)
	}
	send(command, http.StatusConflict)
	bookmarkExec(t, admin, "UPDATE exam_session SET command_status='completed' WHERE tenant_id=$1 AND id=$2", tenant, session["id"])
	input.TemplateID = private
	send("deny-private-template", http.StatusBadRequest)

	var count int
	if err := gateway.QueryRowContext(t.Context(), `SELECT count(*) FROM exam_template`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unscoped connection retained template visibility: rows=%d err=%v", count, err)
	}
	ctx := db.WithTenant(t.Context(), foreignTenant)
	var ownCount, foreignCount int
	if err := gateway.QueryRowContext(ctx, `
SELECT count(*) FILTER (WHERE id=$1), count(*) FILTER (WHERE id=$2) FROM exam_template`, own, foreign).
		Scan(&ownCount, &foreignCount); err != nil || ownCount != 0 || foreignCount != 1 {
		t.Fatalf("foreign tenant did not regain its own scope: own=%d foreign=%d err=%v", ownCount, foreignCount, err)
	}
}

func assertExamSessionReportTenantRoutes(t *testing.T, gateway *sql.DB, router http.Handler, token, command string, session map[string]any, tenant, foreignTenant string) {
	t.Helper()
	sessionID := e2eString(t, session, "id")
	receipt := e2eGetJSON(t, router, "/api/v1/exam-sessions/commands/"+command, token, http.StatusOK)["command"].(map[string]any)
	if restored := receipt["exam_session"].(map[string]any); restored["id"] != sessionID || restored["template_id"] != session["template_id"] {
		t.Fatalf("session replay lost the shared template: %#v", receipt)
	}
	examID := e2eString(t, session["exams"].([]any)[0].(map[string]any), "id")
	// 旧同步导出把 CSV 回执和报告行同事务写入。两次用相同命令时须重放原字节，且只有一条报告记录。
	exportPath := "/api/v1/exams/" + examID + "/reports/export"
	headers := map[string]string{"Idempotency-Key": "exam-session-report-rls"}
	first := e2eExpectStatus(t, router, http.MethodPost, exportPath, token, "", http.StatusOK, headers)
	replay := e2eExpectStatus(t, router, http.MethodPost, exportPath, token, "", http.StatusOK, headers)
	reportID := first.Header().Get("X-EduGrade-Report-ID")
	rows, err := csv.NewReader(bytes.NewReader(first.Body.Bytes())).ReadAll()
	if reportID == "" || replay.Header().Get("X-EduGrade-Report-ID") != reportID ||
		!bytes.Equal(first.Body.Bytes(), replay.Body.Bytes()) || err != nil || len(rows) < 2 {
		t.Fatalf("invalid synchronous report receipt: id=%q replay=%q rows=%d err=%v", reportID, replay.Header().Get("X-EduGrade-Report-ID"), len(rows), err)
	}
	const scopeCounts = `SELECT (SELECT count(*) FROM exam_session WHERE id=$1),
 (SELECT count(*) FROM report WHERE id=$2 AND exam_id=$3 AND status='succeeded'),
 (SELECT count(*) FROM report WHERE exam_id=$3)`
	for _, scope := range []string{tenant, foreignTenant, auth.PlatformTenantID, "", tenant} {
		var got, want [3]int
		if scope == tenant {
			want = [3]int{1, 1, 1}
		}
		err := gateway.QueryRowContext(db.WithTenant(t.Context(), scope), scopeCounts, sessionID, reportID, examID).Scan(&got[0], &got[1], &got[2])
		if err != nil || got != want {
			t.Fatalf("scope %q session/report counts=%v, want %v: %v", scope, got, want, err)
		}
	}
}

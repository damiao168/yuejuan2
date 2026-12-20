package server

import (
	"database/sql"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
)

func TestActivityEventTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	e2eActivatePostgresUsers(t, admin, "platform", []string{"platform_admin"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRLSRouter(runtime, maintenanceRLSFixturePool(t, admin, dsn))
	schoolToken := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	platformToken := e2eLoginWithTenant(t, router, "platform", "platform_admin", e2ePassword)

	school := e2ePostJSON(t, router, http.MethodPost, "/api/v1/schools", schoolToken,
		`{"name":"Synthetic activity school","code":"activity-rls"}`, http.StatusCreated)["school"].(map[string]any)
	createExam := func(name string) string {
		t.Helper()
		exam := e2ePostJSON(t, router, http.MethodPost, "/api/v1/exams", schoolToken, story056JSON(t, map[string]any{
			"school_id": e2eString(t, school, "id"), "name": name, "subject": "math", "exam_type": "quiz",
			"total_score": 10, "grading_mode": "human_review_required", "publish_policy": "manual_after_confirmation", "class_ids": []string{},
		}), http.StatusCreated)["exam"].(map[string]any)
		return e2eString(t, exam, "id")
	}
	// 仅在本测试独占的克隆库阻断新活动。用另一连接确认考试、审计摘要和学校归属均已提交。
	bookmarkExec(t, admin, `ALTER TABLE activity_event ADD CONSTRAINT reject_test_activity CHECK (event_type<>'exam.created') NOT VALID`)
	failedProjection := createExam("Synthetic failed activity")
	var retained int
	if err := admin.QueryRowContext(t.Context(), `SELECT count(*) FROM exam e
JOIN audit_log a ON a.tenant_id=e.tenant_id AND a.target_id=e.id AND a.action='exam.created' AND a.record_hash IS NOT NULL
JOIN audit_log_scope s ON s.audit_id=a.id AND s.tenant_id=e.tenant_id AND s.school_id=e.school_id AND s.exam_id=e.id
WHERE e.id=$1 AND NOT EXISTS(SELECT FROM activity_event WHERE source_audit_id=a.id)`, failedProjection).Scan(&retained); err != nil || retained != 1 {
		t.Fatalf("failed activity lost the exam or its audit: count=%d err=%v", retained, err)
	}
	bookmarkExec(t, admin, `ALTER TABLE activity_event DROP CONSTRAINT reject_test_activity`)
	local := readRLSActivity(t, admin, createExam("Synthetic recovered activity"), "exam.created")
	foreign := seedForeignRLSActivity(t, admin, runtime)
	if local.tenant == foreign.tenant || local.actor == foreign.actor {
		t.Fatal("activity fixture must use different tenants and actor labels")
	}

	recent := e2eGetJSON(t, router, "/api/v1/dashboard/summary", schoolToken, http.StatusOK)["recent_activities"].([]any)
	foundLocal := false
	for _, item := range recent {
		switch item.(map[string]any)["id"] {
		case local.id:
			foundLocal = true
		case foreign.id:
			t.Fatalf("school dashboard included a foreign activity: %+v", item)
		}
	}
	if !foundLocal {
		t.Fatalf("school dashboard did not receive its projected event: %+v", recent)
	}
	// 平台请求由入口授权并按目标学校绑定。运行池中平台身份本身仍然看不到任一学校的源行。
	for _, expected := range []rlsActivityFixture{local, foreign, local} {
		path := "/api/v1/platform/schools/" + expected.tenant + "/activity?limit=1"
		e2eExpectStatus(t, router, http.MethodGet, path, "", "", http.StatusUnauthorized)
		activities := e2eGetJSON(t, router, path, platformToken, http.StatusOK)["activities"].([]any)
		if len(activities) != 1 || activities[0].(map[string]any)["id"] != expected.id ||
			activities[0].(map[string]any)["actor_name"] != expected.actor {
			t.Fatalf("platform saw the wrong school event or display name: %+v", activities)
		}
		e2eExpectStatus(t, router, http.MethodGet, path, schoolToken, "", http.StatusForbidden)
	}
	e2eExpectStatus(t, router, http.MethodGet, "/api/v1/platform/schools/"+uuid.NewString()+"/activity", platformToken, "", http.StatusNotFound)
	for _, check := range []struct {
		tenant string
		want   int
	}{{local.tenant, 1}, {auth.PlatformTenantID, 0}, {"", 0}, {foreign.tenant, 1}} {
		var count int
		ctx := db.WithTenant(t.Context(), check.tenant)
		if err := runtime.QueryRowContext(ctx, `SELECT count(*) FROM activity_event WHERE id IN ($1,$2)`, local.id, foreign.id).Scan(&count); err != nil || count != check.want {
			t.Fatalf("scope %q had %d events, expected %d: %v", check.tenant, count, check.want, err)
		}
	}
}

type rlsActivityFixture struct {
	id, tenant, actor string
}

func readRLSActivity(t *testing.T, admin *sql.DB, examID, eventType string) rlsActivityFixture {
	t.Helper()
	var result rlsActivityFixture
	if err := admin.QueryRowContext(t.Context(), `SELECT e.id::text,e.tenant_id::text,u.display_name
FROM activity_event e JOIN app_user u ON u.tenant_id=e.tenant_id AND u.id=e.actor_id
WHERE e.exam_id=$1 AND e.event_type=$2`, examID, eventType).Scan(&result.id, &result.tenant, &result.actor); err != nil {
		t.Fatalf("auth audit did not create activity for exam %s: %v", examID, err)
	}
	return result
}

func seedForeignRLSActivity(t *testing.T, admin, runtime *sql.DB) rlsActivityFixture {
	t.Helper()
	tenant, school, actor, exam := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	bookmarkExec(t, admin, `INSERT INTO tenant(id,tenant_id,code,name,status) VALUES($1,$1,$2,'Synthetic foreign activity tenant','active')`, tenant, tenant)
	bookmarkExec(t, admin, `INSERT INTO school(id,tenant_id,code,name,status) VALUES($1,$2,$3,'Synthetic foreign activity school','active')`, school, tenant, school)
	bookmarkExec(t, admin, `INSERT INTO app_user(id,tenant_id,school_id,username,display_name,password_hash,status)
VALUES($1,$2,$3,'activity-rls-foreign','Synthetic foreign activity actor','unused','active')`, actor, tenant, school)
	bookmarkExec(t, admin, `INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES($1,$2,$3,'Synthetic foreign activity exam','math','quiz',10,'draft','human_review_required','manual_after_confirmation',$4)`, exam, tenant, school, actor)
	if err := auth.NewPostgresStore(runtime).Audit(db.WithTenant(t.Context(), tenant), auth.AuditEvent{
		TenantID: tenant, ActorID: actor, Action: "exam.created", TargetType: "exam", TargetID: exam,
	}); err != nil {
		t.Fatal(err)
	}
	return readRLSActivity(t, admin, exam, "exam.created")
}

package server

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
)

func TestOrchestrationEvidenceTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin", "grader", "teacher"})
	e2eActivatePostgresUsers(t, admin, "platform", []string{"platform_admin"})
	f := seedBookmarkPostgresFixture(t, admin)
	_, _, candidateID := seedAIHumanDisagreementSource(t, admin, f)
	// 另起一场无阅卷任务的考试，归档阻止项才能唯一归因于本轮编排。
	examID := uuid.NewString()
	bookmarkExec(t, admin, `INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
SELECT $1,tenant_id,school_id,'Synthetic orchestration exam',subject,exam_type,total_score,'draft',grading_mode,publish_policy,created_by
FROM exam WHERE tenant_id=$2 AND id=$3`, examID, f.tenant, f.exam)
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	manager := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	platform := e2eLoginWithTenant(t, router, "platform", "platform_admin", e2ePassword)
	const runs = "/api/v1/orchestrations"
	archivePath := "/api/v1/exam-management/standalone/" + examID + "/archive-check"
	assertUnfinished := func(want bool) {
		t.Helper()
		check := e2eGetJSON(t, router, archivePath, manager, http.StatusOK)["check"].(map[string]any)
		found := false
		blockers, _ := check["blockers"].([]any)
		for _, item := range blockers {
			blocker := item.(map[string]any)
			found = found || (blocker["code"] == "unfinished_work" && blocker["exam_id"] == examID)
		}
		if found != want {
			t.Fatalf("unfinished orchestration blocker=%t want=%t: %+v", found, want, check)
		}
	}
	assertUnfinished(false)
	in := story056JSON(t, map[string]any{"workflow_type": "review_pipeline", "target_type": "exam", "target_id": examID})
	run := e2ePostJSON(t, router, http.MethodPost, runs, manager, in, http.StatusCreated)["run"].(map[string]any)
	runPath := runs + "/" + e2eString(t, run, "id")
	taskInput := `{"agent_type":"evidence_check_agent","input_ref":{"kind":"synthetic"},"max_attempts":2}`
	task := e2ePostJSON(t, router, http.MethodPost, runPath+"/tasks", manager, taskInput, http.StatusCreated)["task"].(map[string]any)
	taskPath := "/api/v1/agent-tasks/" + e2eString(t, task, "id")
	// PostgreSQL 会接受带括号的 UUID。新查询仍须按旧文本规则拒绝，不得查到或启动真实任务。
	noncanonicalRun := runs + "/" + url.PathEscape("{"+e2eString(t, run, "id")+"}")
	noncanonicalTask := "/api/v1/agent-tasks/" + url.PathEscape("{"+e2eString(t, task, "id")+"}")
	e2eExpectStatus(t, router, http.MethodGet, noncanonicalRun, manager, "", http.StatusNotFound)
	e2eExpectStatus(t, router, http.MethodPost, noncanonicalRun+"/tasks", manager, taskInput, http.StatusNotFound)
	e2eExpectStatus(t, router, http.MethodPost, noncanonicalTask+"/start", manager, "{}", http.StatusNotFound)
	assertUnfinished(true)
	e2eExpectStatus(t, router, http.MethodGet, runPath, platform, "", http.StatusNotFound)
	e2eExpectStatus(t, router, http.MethodPost, runPath+"/tasks", platform, taskInput, http.StatusNotFound)
	e2eExpectStatus(t, router, http.MethodPost, taskPath+"/start", platform, "{}", http.StatusNotFound)
	started := e2ePostJSON(t, router, http.MethodPost, taskPath+"/start", manager, "{}", http.StatusOK)["task"].(map[string]any)
	if started["status"] != "running" {
		t.Fatalf("task did not start: %+v", started)
	}
	finished := e2ePostJSON(t, router, http.MethodPost, taskPath+"/complete", manager,
		`{"output_ref":{"verified":true},"confidence":0.93}`, http.StatusOK)["task"].(map[string]any)
	if finished["status"] != "succeeded" || e2eGetJSON(t, router, runPath, manager, http.StatusOK)["run"].(map[string]any)["status"] != "completed" {
		t.Fatalf("task completion did not settle its parent run: %+v", finished)
	}
	assertUnfinished(false)

	evidencePath := "/api/v1/ai-grades/" + candidateID + "/verify-evidence"
	e2eExpectStatus(t, router, http.MethodPost, evidencePath, platform, "{}", http.StatusNotFound)
	job := e2ePostJSON(t, router, http.MethodPost, evidencePath, manager, "{}", http.StatusCreated)["job"].(map[string]any)
	if job["target_id"] != candidateID || job["tenant_id"] != f.tenant {
		t.Fatalf("evidence route returned the wrong tenant or target: %+v", job)
	}
	for _, scope := range []string{f.tenant, "", auth.PlatformTenantID} {
		ctx := db.WithTenant(t.Context(), scope)
		var count int
		want := 0
		if scope == f.tenant {
			want = 1
		}
		if err := runtime.QueryRowContext(ctx, `SELECT count(*) FROM agent_job WHERE id=$1 AND target_id=$2 AND result IS NOT NULL`,
			e2eString(t, job, "id"), candidateID).Scan(&count); err != nil || count != want {
			t.Fatalf("scope %q evidence claim count=%d want=%d err=%v", scope, count, want, err)
		}
	}
	t.Log("low-privilege orchestration, archive blockers, evidence persistence and foreign-tenant denial passed")
	t.Log("noncanonical orchestration and task UUIDs kept the legacy 404 behavior")
}

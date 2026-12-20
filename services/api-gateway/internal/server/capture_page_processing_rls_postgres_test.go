package server

import (
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestTemplateMatchTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	adminDB := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, adminDB, []string{"tenant_admin"})
	worker := auth.LocalWorkerInput{Username: "page_match_rls_worker", Password: "SyntheticPageMatch321!", RoleCode: auth.RolePageProcessingWorker}
	if err := auth.NewPostgresStore(adminDB).ProvisionLocalWorkers(t.Context(), []auth.LocalWorkerInput{worker}); err != nil {
		t.Fatal(err)
	}
	const bucket = "capture-page-processing-rls"
	objects := files.NewMemoryObjectStorage()
	gateway := panelRoleRLSPostgresDB(t, adminDB, dsn)
	router := e2ePostgresRLSRouterWithFiles(gateway, maintenanceRLSFixturePool(t, adminDB, dsn), objects, e2ePostgresFileConfig(bucket))
	adminToken := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	workerLogin := story056JSON(t, map[string]string{"tenant_code": "platform", "username": worker.Username, "password": worker.Password, "client_type": "service"})
	workerToken := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", workerLogin, http.StatusOK), "access_token")

	fixture := e2eCreateRegistrationDirectFixture(t, adminDB, router, adminToken)
	submissionID, pageID, _ := e2eSeedRegistrationDirectSource(t, adminDB, objects, bucket, fixture, e2eRegistrationPNG(t, 100, 100, 10))
	// 清除夹具的人工页码来源。文件序号仍为 1，正式入队必须先要求视觉匹配。
	if _, err := adminDB.ExecContext(t.Context(), `UPDATE capture_page SET manual_override='{}'::jsonb WHERE tenant_id=$1 AND id=$2`, fixture.tenant, pageID); err != nil {
		t.Fatal(err)
	}
	queued := e2ePostJSON(t, router, http.MethodPost, "/api/v1/submissions/"+submissionID+"/process-pages", adminToken, `{}`, http.StatusAccepted)
	if runs, ok := queued["runs"].([]any); !ok || len(runs) != 0 {
		t.Fatalf("registration must wait for visual matching: %+v", queued)
	}
	const instance = "page-match-rls-instance"
	claim := story056JSON(t, workerruntime.ClaimInput{QueueName: "page-processing", WorkerService: "page-processing",
		WorkerInstanceID: instance, Limit: 1, LeaseSeconds: 300})
	tasks := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/worker/tasks/claim", workerToken, claim, http.StatusOK)["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("claims=%d, want one visual matching task", len(tasks))
	}
	task := tasks[0].(map[string]any)
	if task["tenant_id"] != fixture.tenant || task["source_type"] != "page_template_match_run" || task["task_type"] != "page_template_match" {
		t.Fatalf("platform worker claimed an unexpected task: %+v", task)
	}
	matchID, taskID, lease := e2eString(t, task, "source_id"), e2eString(t, task, "id"), e2eString(t, task, "lease_token")
	headers := map[string]string{workerruntime.TaskIDHeader: taskID, workerruntime.TaskLeaseHeader: lease,
		workerruntime.WorkerServiceHeader: "page-processing", workerruntime.WorkerInstanceIDHeader: instance}
	result := capture.TemplateMatchResultInput{TaskID: taskID, LeaseToken: lease, ResultVersion: "tenant-rls-v1",
		Decision: "matched", SelectedTemplateID: fixture.template, SelectedTemplateContentHash: fixture.templateHash, Score: .95, Margin: .16,
		Candidates: []map[string]any{{"template_id": fixture.template, "template_content_hash": fixture.templateHash,
			"template_page_index": 1, "geometry_passed": true, "score": .95}}}
	path := "/api/v1/internal/page-template-match-runs/" + matchID + "/result"
	body := story056JSON(t, result)
	first := e2ePostJSON(t, router, http.MethodPost, path, workerToken, body, http.StatusOK, headers)
	if replay := e2ePostJSON(t, router, http.MethodPost, path, workerToken, body, http.StatusOK, headers); !reflect.DeepEqual(first, replay) {
		t.Fatalf("template match replay changed the stored response")
	}
	run := first["run"].(map[string]any)
	registrations := first["registration_runs"].([]any)
	if run["id"] != matchID || run["decision"] != "matched" || len(registrations) != 1 {
		t.Fatalf("matching did not queue exactly one registration: %+v", first)
	}
	regID := e2eString(t, registrations[0].(map[string]any), "id")
	// 故意不加租户谓词，靠运行角色和连接上下文本身验证匹配及派生配准的可见性。
	for _, scope := range []struct {
		ctxTenant string
		want      int
	}{{fixture.tenant, 1}, {auth.PlatformTenantID, 0}, {"", 0}} {
		ctx := t.Context()
		if scope.ctxTenant != "" {
			ctx = db.WithTenant(ctx, scope.ctxTenant)
		}
		var matches, runs int
		if err := gateway.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM page_template_match_run WHERE id=$1),
 (SELECT count(*) FROM page_registration_run WHERE id=$2)`, matchID, regID).Scan(&matches, &runs); err != nil ||
			matches != scope.want || runs != scope.want {
			t.Fatalf("scope %q sees matches=%d registrations=%d, want %d each: %v", scope.ctxTenant, matches, runs, scope.want, err)
		}
	}
}

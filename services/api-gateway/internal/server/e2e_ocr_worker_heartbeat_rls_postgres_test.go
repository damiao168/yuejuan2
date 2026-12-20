package server

import (
	"bytes"
	"database/sql"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/ocr"
	"edugrade-enterprise/services/api-gateway/internal/submission"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestOCRWorkerHeartbeatTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	owner := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, owner, []string{"tenant_admin"})
	account := auth.LocalWorkerInput{Username: "ocr_platform_rls", Password: "SyntheticOcrRls321!", RoleCode: auth.RoleOCRWorker}
	if err := auth.NewPostgresStore(owner).ProvisionLocalWorkers(t.Context(), []auth.LocalWorkerInput{account}); err != nil {
		t.Fatal(err)
	}
	primary := panelRoleRLSPostgresDB(t, owner, dsn)
	maintenance := maintenanceRLSFixturePool(t, owner, dsn)
	router := e2ePostgresRLSRouter(primary, maintenance)
	admin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	platform := workerRLSLogin(t, router, "platform", account.Username, account.Password)
	school := workerRLSLogin(t, router, "demo", auditFixtureOCRWorkerUsername, e2ePassword)
	pageWorker := workerRLSLogin(t, router, "demo", auditFixtureWorkerUsername, e2ePassword)
	f := e2eCreateStory056AcceptanceFixture(t, owner, router, admin, "ocr-rls")
	page := readyOCRRLSPage(t, primary, f)
	createPath := "/api/v1/submissions/" + page.SubmissionID + "/ocr-tasks"
	create := func(key string) string {
		t.Helper()
		resp := e2ePostJSON(t, router, http.MethodPost, createPath, admin,
			`{"engine":"synthetic","engine_version":"v1","min_confidence":0.8}`, http.StatusCreated, map[string]string{"Idempotency-Key": key})
		return e2eString(t, resp["task"].(map[string]any), "id")
	}
	sourceID := create("ocr-source-first")
	if create("ocr-source-first") != sourceID {
		t.Fatal("OCR creation replay returned a different task")
	}
	// 租户管理员可建任务，页面处理服务可领自己的队列。两者都不能列出 OCR 待办。
	const pendingPath = "/api/v1/ocr-tasks/pending"
	e2eExpectStatus(t, router, http.MethodGet, pendingPath, "", "", http.StatusUnauthorized)
	e2eExpectStatus(t, router, http.MethodGet, pendingPath, admin, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodGet, pendingPath, pageWorker, "", http.StatusForbidden)
	// 普通待办查询不跨校。平台 Worker 只能通过队列领取取得答题页能力。
	for _, tc := range []struct {
		token string
		want  int
	}{{platform, 0}, {school, 1}} {
		pending := e2eGetJSON(t, router, pendingPath, tc.token, http.StatusOK)["tasks"].([]any)
		if len(pending) != tc.want || tc.want == 1 && pending[0].(map[string]any)["id"] != sourceID {
			t.Fatalf("unexpected OCR pending list, got %d entries, want %d", len(pending), tc.want)
		}
	}
	const instance = "ocr-rls-platform-instance"
	claim := workerruntime.ClaimInput{QueueName: "ocr", WorkerService: "ocr-worker", WorkerInstanceID: instance, Limit: 2, LeaseSeconds: 300}
	claimSource := func(id string) map[string]string {
		t.Helper()
		claimed := e2ePostJSON(t, router, http.MethodPost, workerRuntimeTaskPath+"/claim", platform, story056JSON(t, claim), http.StatusOK)["tasks"].([]any)
		if len(claimed) != 1 {
			t.Fatalf("expected one OCR runtime lease, got %d", len(claimed))
		}
		task := claimed[0].(map[string]any)
		if task["source_id"] != id || task["source_type"] != "ocr_task" || task["tenant_id"] != f.TenantID {
			t.Fatal("OCR lease points to the wrong source or school")
		}
		return map[string]string{workerruntime.TaskIDHeader: e2eString(t, task, "id"), workerruntime.TaskLeaseHeader: e2eString(t, task, "lease_token"),
			workerruntime.WorkerServiceHeader: claim.WorkerService, workerruntime.WorkerInstanceIDHeader: instance}
	}
	proof := claimSource(sourceID)
	taskID, lease := proof[workerruntime.TaskIDHeader], proof[workerruntime.TaskLeaseHeader]
	path := "/api/v1/ocr-tasks/" + sourceID
	otherID := create("ocr-source-second")
	e2eExpectStatus(t, router, http.MethodGet, path+"/input", platform, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodGet, path+"/input", pageWorker, "", http.StatusForbidden, proof)
	e2eExpectStatus(t, router, http.MethodGet, "/api/v1/ocr-tasks/"+otherID+"/input", platform, "", http.StatusForbidden, proof)
	pages := e2ePostJSON(t, router, http.MethodGet, path+"/input", platform, "", http.StatusOK, proof)["pages"].([]any)
	if len(pages) != 1 || pages[0].(map[string]any)["id"] != page.ID {
		t.Fatal("OCR input did not resolve the leased school page")
	}
	e2eExpectStatus(t, router, http.MethodPost, path+"/start", platform, "{}", http.StatusOK, proof)
	beat := workerruntime.HeartbeatInput{LeaseToken: lease, WorkerService: claim.WorkerService, WorkerInstanceID: instance,
		LeaseSeconds: 300, State: workerruntime.StatusRunning, Progress: map[string]any{"page": 1}}
	e2eExpectStatus(t, router, http.MethodPost, workerRuntimeTaskPath+"/"+taskID+"/heartbeat", platform, story056JSON(t, beat), http.StatusOK, proof)

	result := ocr.CompleteTaskInput{RuntimeTaskID: taskID, RuntimeLeaseToken: lease, WorkerID: instance, ModelVersion: "synthetic-v1",
		Results: []ocr.ResultInput{{SubmissionPageID: page.ID, Text: "synthetic", Confidence: 0.72,
			BBox: []float64{0.1, 0.2, 0.3, 0.4}, SourceImageFileID: page.FileAssetID}}}
	finish := func(status int) []byte {
		t.Helper()
		return e2eExpectStatus(t, router, http.MethodPost, path+"/results", platform, story056JSON(t, result), status, proof).Body.Bytes()
	}
	first := finish(http.StatusOK)
	if !bytes.Equal(first, finish(http.StatusOK)) {
		t.Fatal("OCR result replay changed the original response")
	}
	result.Results[0].Text = "changed"
	finish(http.StatusConflict)
	e2eExpectStatus(t, router, http.MethodGet, path+"/input", platform, "", http.StatusForbidden, proof)
	current := e2eGetJSON(t, router, path, admin, http.StatusOK)["task"].(map[string]any)
	if current["status"] != "completed" || current["requires_human_review"] != true || current["result_count"] != float64(1) {
		t.Fatal("low confidence OCR result was not preserved as one review item")
	}
	// 同一实例再次轮询，只更新平台心跳。错误租约应回滚另一任务的失败写入，随后还可用本次租约正常结算。
	second := claimSource(otherID)
	failurePath := "/api/v1/ocr-tasks/" + otherID + "/failure"
	failure := ocr.FailTaskInput{RuntimeTaskID: second[workerruntime.TaskIDHeader], RuntimeLeaseToken: lease, ErrorMessage: "synthetic-ocr-failure"}
	e2eExpectStatus(t, router, http.MethodPost, failurePath, platform, story056JSON(t, failure), http.StatusConflict, second)
	if e2eGetJSON(t, router, "/api/v1/ocr-tasks/"+otherID, admin, http.StatusOK)["task"].(map[string]any)["status"] != "queued" {
		t.Fatal("wrong OCR lease changed source state")
	}
	failure.RuntimeLeaseToken = second[workerruntime.TaskLeaseHeader]
	failed := e2ePostJSON(t, router, http.MethodPost, failurePath, platform, story056JSON(t, failure), http.StatusOK, second)["task"].(map[string]any)
	if failed["status"] != "failed" || failed["tenant_id"] != f.TenantID {
		t.Fatal("OCR failure lost the school task scope")
	}
	assertOCRHeartbeatScopes(t, primary, maintenance, f.TenantID, sourceID, instance)
}

func readyOCRRLSPage(t *testing.T, primary *sql.DB, f story056AcceptanceFixture) submission.SubmissionPage {
	t.Helper()
	ctx := db.WithTenant(t.Context(), f.TenantID)
	store := submission.NewPostgresStore(primary)
	item, err := store.Create(ctx, f.TenantID, f.ExamID, f.AdminID, submission.CreateSubmissionInput{
		StudentID: f.StudentIDs[0], SourceType: "pdf_upload", ExpectedPageCount: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	page, err := store.AddPage(ctx, f.TenantID, item.ID, f.AdminID, submission.AddPageInput{FileAssetID: f.PaperFileAssetID, PageNo: 1})
	if err != nil {
		t.Fatal(err)
	}
	// 用合成质检结论通过正式答卷冻结流程，后续 OCR 同样在低权限池内运行。
	if _, err := store.ApplyPageQualityResult(ctx, f.TenantID, submission.ApplyPageQualityInput{
		SubmissionID: item.ID, PageID: page.ID, QualityStatus: "passed",
	}); err != nil {
		t.Fatal(err)
	}
	current, err := store.Get(ctx, f.TenantID, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateStatus(ctx, f.TenantID, item.ID, f.AdminID, "ready_for_ocr", current.Revision); err != nil {
		t.Fatal(err)
	}
	return page
}

func assertOCRHeartbeatScopes(t *testing.T, primary, maintenance *sql.DB, tenant, source, instance string) {
	t.Helper()
	// 同一实例的轮询心跳属于平台，续租进度属于任务所在学校。刻意不带租户条件来验证数据库隔离。
	const facts = `SELECT
  (SELECT count(*) FROM ocr_task t JOIN ocr_result r ON r.tenant_id=t.tenant_id AND r.ocr_task_id=t.id
     WHERE t.id=$1 AND t.completion_payload_hash IS NOT NULL AND t.attempt_count=1 AND r.text='synthetic'),
  count(*) FILTER (WHERE metadata->>'state'='polling'),
  count(*) FILTER (WHERE metadata->>'state'='running' AND metadata->>'page'='1')
FROM agent_worker_heartbeat WHERE worker_instance_id=$2 AND worker_service='ocr-worker' AND queue_name='ocr'`
	for _, tc := range []struct {
		scope string
		want  [3]int
	}{{tenant, [3]int{1, 0, 1}}, {auth.PlatformTenantID, [3]int{0, 1, 0}}, {"", [3]int{}}, {tenant, [3]int{1, 0, 1}}} {
		var got [3]int
		err := primary.QueryRowContext(db.WithTenant(t.Context(), tc.scope), facts, source, instance).Scan(&got[0], &got[1], &got[2])
		if err != nil || got != tc.want {
			t.Fatalf("scope %q OCR and heartbeat facts=%v want=%v err=%v", tc.scope, got, tc.want, err)
		}
	}
	var global [3]int
	err := maintenance.QueryRowContext(db.WithTenantMaintenance(t.Context()), facts, source, instance).Scan(&global[0], &global[1], &global[2])
	if err != nil || global != [3]int{1, 1, 1} {
		t.Fatalf("maintenance OCR and heartbeat counts=%v err=%v", global, err)
	}
}

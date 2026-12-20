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
	"github.com/google/uuid"
)

func TestPageRegistrationCorrectionTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	adminDB := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, adminDB, []string{"tenant_admin"})
	worker := auth.LocalWorkerInput{Username: "registration_correction_worker", Password: "SyntheticCorrection321!", RoleCode: auth.RolePageProcessingWorker}
	if err := auth.NewPostgresStore(adminDB).ProvisionLocalWorkers(t.Context(), []auth.LocalWorkerInput{worker}); err != nil {
		t.Fatal(err)
	}
	const bucket = "registration-correction-rls"
	objects := files.NewMemoryObjectStorage()
	gateway := panelRoleRLSPostgresDB(t, adminDB, dsn)
	router := e2ePostgresRLSRouterWithFiles(gateway, maintenanceRLSFixturePool(t, adminDB, dsn), objects, e2ePostgresFileConfig(bucket))
	adminToken := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	workerLogin := story056JSON(t, map[string]string{"tenant_code": "platform", "username": worker.Username, "password": worker.Password, "client_type": "service"})
	workerToken := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", workerLogin, http.StatusOK), "access_token")

	fixture := e2eCreateRegistrationDirectFixture(t, adminDB, router, adminToken)
	_, pageID, sourceID := e2eSeedRegistrationDirectSource(t, adminDB, objects, bucket, fixture, e2eRegistrationPNG(t, 100, 100, 10))
	var baseRun, batchID string
	var pageRevision int
	// 夹具从已存在的配准开始。校正、任务租约、上传、结果、应用及撤销全部使用正式 HTTP 入口。
	err := adminDB.QueryRowContext(t.Context(), `
WITH run AS (
 INSERT INTO page_registration_run(tenant_id,capture_page_id,submission_page_id,source_file_asset_id,source_sha256,template_id,template_content_hash,page_no,profile_version,processing_status,match_status,registered_file_asset_id)
 SELECT p.tenant_id,p.id,p.submission_page_id,a.id,a.hash_sha256,$4,$5,1,'fixture-v1','completed','matched',a.id
 FROM capture_page p JOIN file_asset a ON a.tenant_id=p.tenant_id AND a.id=$3
 WHERE p.tenant_id=$1 AND p.id=$2
 RETURNING id
)
SELECT run.id::text,p.capture_batch_id::text,p.revision FROM run CROSS JOIN capture_page p WHERE p.tenant_id=$1 AND p.id=$2`,
		fixture.tenant, pageID, sourceID, fixture.template, fixture.templateHash).Scan(&baseRun, &batchID, &pageRevision)
	if err != nil {
		t.Fatal(err)
	}
	points := []capture.NormalizedPoint{{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 1, Y: 1}, {X: 0, Y: 1}}
	// 正式创建入口要求提交两组对应点。普通模式校验后固定使用模板四角。
	create := story056JSON(t, capture.CreateRegistrationCorrectionInput{PageRevision: pageRevision, SourcePoints: points, TemplatePoints: points})
	const correctionPath = "/api/v1/page-registration-corrections/"
	draft := e2ePostJSON(t, router, http.MethodPost, "/api/v1/page-registration-runs/"+baseRun+"/corrections", adminToken, create, http.StatusCreated)["correction"].(map[string]any)
	id := e2eString(t, draft, "id")
	path := correctionPath + id
	if draft["status"] != "draft" || draft["capture_page_id"] != pageID {
		t.Fatalf("unexpected correction draft: %+v", draft)
	}
	otherTenant := uuid.NewString()
	bookmarkExec(t, adminDB, `INSERT INTO tenant(id,tenant_id,code,name,status) VALUES($1::uuid,$1::uuid,$2,'Synthetic correction tenant','active')`, otherTenant, otherTenant)
	// 不用租户过滤条件，实际检查业务连接的行策略会隐藏其他租户和无上下文的校正记录。
	for _, tc := range []struct {
		name, tenant string
		want         int
	}{{"own", fixture.tenant, 1}, {"foreign", otherTenant, 0}, {"unscoped", "", 0}} {
		ctx := t.Context()
		if tc.tenant != "" {
			ctx = db.WithTenant(ctx, tc.tenant)
		}
		var count int
		if err := gateway.QueryRowContext(ctx, `SELECT count(*) FROM page_registration_correction WHERE id=$1`, id).Scan(&count); err != nil || count != tc.want {
			t.Fatalf("%s correction rows=%d, want %d: %v", tc.name, count, tc.want, err)
		}
	}

	queued := e2ePostJSON(t, router, http.MethodPost, path+"/preview", adminToken, story056JSON(t, map[string]any{"revision": draft["revision"]}), http.StatusAccepted)["correction"].(map[string]any)
	const instance = "correction-preview-instance"
	claim := story056JSON(t, workerruntime.ClaimInput{QueueName: "page-processing", WorkerService: "page-processing", WorkerInstanceID: instance, Limit: 1, LeaseSeconds: 300})
	tasks := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/worker/tasks/claim", workerToken, claim, http.StatusOK)["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("claimed %d correction tasks, want 1", len(tasks))
	}
	task := tasks[0].(map[string]any)
	if task["source_id"] != id || task["task_type"] != "page_registration_correction_preview" || task["id"] != queued["runtime_task_id"] {
		t.Fatalf("worker claimed an unrelated correction task: %+v", task)
	}
	taskID, lease := e2eString(t, task, "id"), e2eString(t, task, "lease_token")
	headers := map[string]string{workerruntime.TaskIDHeader: taskID, workerruntime.TaskLeaseHeader: lease,
		workerruntime.WorkerServiceHeader: "page-processing", workerruntime.WorkerInstanceIDHeader: instance}
	const ownerType = "page_registration_correction_preview"
	previewPNG := e2eRegistrationPNG(t, 100, 100, 20)
	wrongOwner := uuid.NewString()
	e2eWorkerProxyPNG(t, router, workerToken, headers, fixture.exam, ownerType, wrongOwner, "registered.png", previewPNG, http.StatusForbidden)
	e2eAssertNoWorkerProxyAsset(t, adminDB, ownerType, wrongOwner)
	upload := func(name string, width, height int, shade uint8) files.FileResponse {
		t.Helper()
		return e2eWorkerProxyPNG(t, router, workerToken, headers, fixture.exam, ownerType, id, name,
			e2eRegistrationPNG(t, width, height, shade), http.StatusCreated)
	}
	preview := upload("registered.png", 100, 100, 20)
	if preview.TenantID != fixture.tenant || preview.OwnerID != id || preview.ExamID != fixture.exam {
		t.Fatalf("preview upload did not keep the claimed tenant, exam, and correction: %+v", preview)
	}
	root := upload("ordinary.png", 20, 20, 30)
	child := upload("child.png", 20, 20, 40)
	group := upload("group.png", 80, 50, 50)
	groupBox := map[string]any{"x": .10, "y": .40, "width": .80, "height": .50}
	groupPixels := map[string]any{"x": 10, "y": 40, "width": 80, "height": 50}
	groupCrop := map[string]any{"id": registrationDirectGroupID, "question_ids": []string{fixture.child, fixture.missing},
		"file_asset_id": group.ID, "sha256": group.HashSHA256, "normalized_bbox": groupBox, "pixel_bbox": groupPixels}
	identity := []any{[]int{1, 0, 0}, []int{0, 1, 0}, []int{0, 0, 1}}
	result := capture.CorrectionPreviewResultInput{
		TaskID: taskID, LeaseToken: lease, ResultVersion: "correction-rls-v1", PreviewRegisteredFileAssetID: preview.ID, PreviewRegisteredSHA256: preview.HashSHA256,
		Coverage: 1, SourceToTemplate: identity, TemplateToSource: identity, ValidationReport: map[string]any{"valid": true},
		Segments: []capture.SegmentCropInput{
			{QuestionID: fixture.ordinary, FileAssetID: root.ID, SHA256: root.HashSHA256,
				NormalizedBBox: map[string]any{"x": .10, "y": .10, "width": .20, "height": .20}, PixelBBox: map[string]any{"x": 10, "y": 10, "width": 20, "height": 20}},
			{QuestionID: fixture.child, FileAssetID: child.ID, SHA256: child.HashSHA256,
				NormalizedBBox: map[string]any{"x": .20, "y": .50, "width": .20, "height": .20, "grading_group": groupCrop}, PixelBBox: map[string]any{"x": 20, "y": 50, "width": 20, "height": 20}},
			{QuestionID: fixture.missing, FileAssetID: group.ID, SHA256: group.HashSHA256,
				NormalizedBBox: map[string]any{"x": .10, "y": .40, "width": .80, "height": .50, "grading_group": groupCrop, "answer_scope": "grading_group"}, PixelBBox: groupPixels},
		},
	}
	resultPath := "/api/v1/internal/page-registration-corrections/" + id + "/result"
	body := story056JSON(t, result)
	first := e2ePostJSON(t, router, http.MethodPost, resultPath, workerToken, body, http.StatusOK, headers)
	if replay := e2ePostJSON(t, router, http.MethodPost, resultPath, workerToken, body, http.StatusOK, headers); !reflect.DeepEqual(first, replay) {
		t.Fatal("same correction lease and payload did not replay the saved result")
	}
	ready := first["correction"].(map[string]any)
	if ready["status"] != "preview_ready" || ready["preview_registered_file_asset_id"] != preview.ID {
		t.Fatalf("correction preview was not committed: %+v", ready)
	}
	decision := func(suffix string, previous map[string]any) map[string]any {
		t.Helper()
		body := story056JSON(t, map[string]any{"revision": previous["revision"], "reason": "synthetic correction review"})
		return e2ePostJSON(t, router, http.MethodPost, path+suffix, adminToken, body, http.StatusOK)["correction"].(map[string]any)
	}
	applied := decision("/apply", ready)
	if applied["status"] != "applied" || e2eString(t, applied, "applied_registration_run_id") == baseRun {
		t.Fatalf("correction did not create a new applied run: %+v", applied)
	}
	undone := decision("/undo", applied)
	if undone["status"] != "undone" || e2eGetJSON(t, router, path, adminToken, http.StatusOK)["correction"].(map[string]any)["status"] != "undone" {
		t.Fatalf("tenant did not read its undone correction: %+v", undone)
	}
	var operations int
	if err := adminDB.QueryRowContext(t.Context(), `SELECT count(*) FROM capture_operation WHERE tenant_id=$1 AND capture_batch_id=$2 AND target_id=$3 AND operation IN ('registration_correction_apply','registration_correction_undo')`,
		fixture.tenant, batchID, id).Scan(&operations); err != nil || operations != 2 {
		t.Fatalf("correction operations=%d, want one apply and one undo: %v", operations, err)
	}
}

package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestPaperImportTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	worker := auth.LocalWorkerInput{Username: "paper_import_rls_worker", Password: "SyntheticImportRLS321!", RoleCode: auth.RolePageProcessingWorker}
	if err := auth.NewPostgresStore(admin).ProvisionLocalWorkers(t.Context(), []auth.LocalWorkerInput{worker}); err != nil {
		t.Fatal(err)
	}
	gatewayDB := panelRoleRLSPostgresDB(t, admin, dsn)
	maintenanceDB := maintenanceRLSFixturePool(t, admin, dsn)
	router := e2ePostgresRLSRouter(gatewayDB, maintenanceDB)
	token := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	tenantID, actorID, examID, firstFileID := seedPaperImportReceiptExam(t, admin)
	secondFile, err := files.NewPostgresStore(admin).Create(t.Context(), files.CreateAssetInput{
		TenantID: tenantID, ExamID: examID, OwnerType: "exam", OwnerID: examID,
		OriginalName: "second.png", ContentType: "image/png", SizeBytes: 1, HashSHA256: strings.Repeat("b", 64),
		StorageBucket: "paper-import-rls", StorageKey: "second.png", Visibility: "tenant", UploadedBy: actorID,
	})
	if err != nil {
		t.Fatal(err)
	}

	create := paper.CreatePaperImportInput{
		Subject: "mathematics",
		Sources: []paper.CreatePaperImportSourceInput{
			{FileAssetID: firstFileID, DocumentIndex: 0, RoleHint: "question"},
			{FileAssetID: secondFile.ID, DocumentIndex: 1, RoleHint: "answer"},
		},
	}
	created := decodePaperImportRLSJob(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/exams/"+examID+"/paper-imports",
		token, story056JSON(t, create), http.StatusCreated, map[string]string{"Idempotency-Key": "paper-import-rls-create"}))
	if created.ID == "" || created.TenantID != tenantID || created.RunID == "" || created.Generation != 1 ||
		created.SourceRevision == "" || len(created.Sources) != 2 ||
		created.Sources[0].FileAssetID != firstFileID || created.Sources[1].FileAssetID != secondFile.ID {
		t.Fatalf("create did not preserve the ordered sources and initial run: %+v", created)
	}

	importPath := "/api/v1/paper-imports/" + created.ID
	replace := paper.ReplacePaperImportSourcesInput{
		ExpectedGeneration: created.Generation,
		Sources: []paper.ReplacePaperImportSourceInput{
			{ID: created.Sources[1].ID, DocumentIndex: 0, RoleHint: "question"},
		},
	}
	// 替换会软删旧来源并作废旧代次。只有重新绑定到当前代次的任务才能发布结果。
	replaced := decodePaperImportRLSJob(t, e2ePostJSON(t, router, http.MethodPut, importPath+"/sources",
		token, story056JSON(t, replace), http.StatusAccepted, map[string]string{"Idempotency-Key": "paper-import-rls-replace"}))
	current := decodePaperImportRLSJob(t, e2eGetJSON(t, router, importPath, token, http.StatusOK))
	if replaced.ID != created.ID || replaced.RunID == "" || replaced.RunID == created.RunID ||
		replaced.SourceRevision == "" || replaced.SourceRevision == created.SourceRevision ||
		current.ID != replaced.ID || current.Generation != 2 || current.Generation != replaced.Generation ||
		current.RunID != replaced.RunID || current.SourceRevision != replaced.SourceRevision ||
		len(current.Sources) != 1 || current.Sources[0].ID != created.Sources[1].ID ||
		current.Sources[0].FileAssetID != secondFile.ID || current.Sources[0].DocumentIndex != 0 || current.Sources[0].RoleHint != "question" {
		t.Fatalf("read did not return the new run and its retained source: replaced=%+v current=%+v", replaced, current)
	}
	assertPaperImportRLSVisibility(t, gatewayDB, tenantID, current.ID)
	completePaperImportRLSDecode(t, maintenanceDB, router, worker, current, secondFile)

	completed := decodePaperImportRLSJob(t, e2eGetJSON(t, router, importPath, token, http.StatusOK))
	if completed.RunID != current.RunID || completed.Generation != current.Generation ||
		len(completed.Sources) != 1 || completed.Sources[0].ID != current.Sources[0].ID ||
		completed.Sources[0].ProcessingStatus != "processed" {
		t.Fatalf("decode did not update the current source: %+v", completed)
	}

	var priorRunStatus string
	var priorSourceDeleted bool
	var parseInputs, parseTasks int
	err = gatewayDB.QueryRowContext(db.WithTenant(t.Context(), tenantID), `
SELECT (SELECT status FROM paper_import_run WHERE id=$1),
       (SELECT deleted_at IS NOT NULL FROM paper_import_source WHERE id=$2),
       (SELECT count(*) FROM paper_import_parse_input WHERE run_id=$3),
       (SELECT count(*) FROM agent_worker_task WHERE paper_import_run_id=$3 AND task_type='paper_parse')`,
		created.RunID, created.Sources[0].ID, current.RunID).Scan(&priorRunStatus, &priorSourceDeleted, &parseInputs, &parseTasks)
	if err != nil || priorRunStatus != "superseded" || !priorSourceDeleted || parseInputs != 1 || parseTasks != 1 {
		t.Fatalf("decode or replay changed past runs or duplicated dispatch: prior=%q removed=%t inputs=%d tasks=%d err=%v",
			priorRunStatus, priorSourceDeleted, parseInputs, parseTasks, err)
	}
}

func decodePaperImportRLSJob(t *testing.T, response map[string]any) paper.PaperImportJob {
	t.Helper()
	raw, err := json.Marshal(response["import"])
	if err != nil {
		t.Fatal(err)
	}
	var job paper.PaperImportJob
	if err := json.Unmarshal(raw, &job); err != nil {
		t.Fatal(err)
	}
	return job
}

func assertPaperImportRLSVisibility(t *testing.T, gatewayDB *sql.DB, tenantID, importID string) {
	t.Helper()
	// 同一业务连接依次访问租户、平台和无作用域。查询只带导入主键，结果由 RLS 决定。
	for _, scope := range []string{tenantID, auth.PlatformTenantID, "", tenantID} {
		var got, want [3]int
		if scope == tenantID {
			want = [3]int{1, 2, 2}
		}
		err := gatewayDB.QueryRowContext(db.WithTenant(t.Context(), scope), `
SELECT (SELECT count(*) FROM paper_import_job WHERE id=$1),
       (SELECT count(*) FROM paper_import_run WHERE paper_import_id=$1),
       (SELECT count(*) FROM paper_import_source WHERE paper_import_id=$1)`, importID).Scan(&got[0], &got[1], &got[2])
		if err != nil || got != want {
			t.Fatalf("wrong job, run or source visibility for scope %q: got=%v want=%v err=%v", scope, got, want, err)
		}
	}
}

func completePaperImportRLSDecode(t *testing.T, maintenanceDB *sql.DB, router http.Handler, worker auth.LocalWorkerInput, job paper.PaperImportJob, file files.FileAsset) {
	t.Helper()
	store := paper.NewPostgresStore(maintenanceDB)
	// 派发先在维护池领取当前代次，再按已领取的租户建立解码任务。
	claimed, ok, err := store.ClaimPendingPaperImportDispatch(db.WithTenantMaintenance(t.Context()), "paper-import-rls", 5*time.Minute)
	if err != nil || !ok || claimed.ID != job.ID || claimed.TenantID != job.TenantID || claimed.RunID != job.RunID {
		t.Fatalf("maintenance dispatch did not claim the current run: job=%+v ok=%t err=%v", claimed, ok, err)
	}
	source := job.Sources[0]
	asset := paper.PaperImportOCRAsset{
		SourceID: source.ID, DocumentIndex: source.DocumentIndex, RoleHint: source.RoleHint, FileAssetID: file.ID, ContentType: file.ContentType,
	}
	if err := store.QueuePaperImportDecode(db.WithTenant(t.Context(), claimed.TenantID), claimed.TenantID, claimed, claimed.CreatedBy,
		[]paper.PaperImportOCRAsset{asset}, nil); err != nil {
		t.Fatalf("queue scoped paper decode: %v", err)
	}

	login := map[string]string{"tenant_code": "platform", "username": worker.Username, "password": worker.Password, "client_type": "service"}
	token := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "",
		story056JSON(t, login), http.StatusOK), "access_token")
	const service, instance = "page-processing", "paper-import-rls"
	claim := workerruntime.ClaimInput{QueueName: "page-processing", WorkerService: service, WorkerInstanceID: instance, Limit: 1, LeaseSeconds: 300}
	tasks := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/worker/tasks/claim",
		token, story056JSON(t, claim), http.StatusOK)["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("expected one decode task, got %+v", tasks)
	}
	task := tasks[0].(map[string]any)
	if task["tenant_id"] != job.TenantID || task["source_id"] != job.ID || task["task_type"] != "layout" {
		t.Fatalf("decode claim returned another import: %+v", task)
	}
	taskID, lease := e2eString(t, task, "id"), e2eString(t, task, "lease_token")
	headers := map[string]string{
		workerruntime.TaskIDHeader: taskID, workerruntime.TaskLeaseHeader: lease,
		workerruntime.WorkerServiceHeader: service, workerruntime.WorkerInstanceIDHeader: instance,
	}
	result := paper.PaperImportDecodeResult{
		TaskID: taskID, LeaseToken: lease,
		Pages: []paper.PaperImportDecodedPage{{
			SourceID: source.ID, Role: source.RoleHint, DocumentIndex: source.DocumentIndex, PageNo: 1,
			FileAssetID: file.ID, SHA256: file.HashSHA256, Width: 420, Height: 600,
		}},
	}
	path := "/api/v1/internal/paper-imports/" + job.ID + "/decode-result"
	for range 2 {
		out := e2ePostJSON(t, router, http.MethodPost, path, token, story056JSON(t, result), http.StatusOK, headers)
		if out["accepted"] != true {
			t.Fatalf("missing decode receipt: %+v", out)
		}
	}
}

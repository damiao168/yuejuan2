package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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

func TestPaperImportInputTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	gatewayDB := panelRoleRLSPostgresDB(t, admin, dsn)
	workerDB := maintenanceRLSFixturePool(t, admin, dsn)
	ctx := t.Context()
	tenant, actor, exam, file := seedPaperImportReceiptExam(t, admin)
	tenantCtx := db.WithTenant(ctx, tenant)
	store := paper.NewPostgresStore(gatewayDB)
	gate := paperApplyGateScenario{Context: ctx, DB: admin, Store: paper.NewPostgresStore(admin),
		Runtime: workerruntime.NewPostgresStore(admin), TenantID: tenant, UserID: actor, ExamID: exam, PaperFileID: file}
	_, objects, job, claimed := e2eCreatePaperOCRRecovery(t, paperParseRecovery{Gate: gate})

	const historicalModel = "PP-FormulaNet_plus-M"
	bookmarkExec(t, admin, `UPDATE paper_import_run SET recognition_policy_snapshot=
'{"version":"paper-recognition.v5","subject_code":"mathematics","formula_enabled":true,"primary_formula_model":"PP-FormulaNet_plus-M"}',
recognition_policy_hash=repeat('a',64) WHERE id=$1`, job.RunID)
	router := e2ePostgresRouterWithObjects(gatewayDB, objects)
	postPaperInputRLSCallbacks(t, router, job, claimed[0], historicalModel)

	var parseTaskID, parseInputID string
	if err := admin.QueryRowContext(ctx, `SELECT id::text,source_id::text FROM agent_worker_task
WHERE paper_import_run_id=$1 AND task_type='paper_parse'`, job.RunID).Scan(&parseTaskID, &parseInputID); err != nil {
		t.Fatal(err)
	}
	// 使用已知的输入主键，确认同一网关连接切换作用域后无法读到之前的租户资料。
	binding, err := store.LoadPaperImportParseRunInput(tenantCtx, tenant, parseInputID)
	if err != nil || binding.RunID != job.RunID || len(binding.Input.Documents) != 1 {
		t.Fatalf("missing tenant parse input: %+v err=%v", binding, err)
	}
	for _, denied := range []string{"", auth.PlatformTenantID} {
		if _, err := store.LoadPaperImportParseRunInput(db.WithTenant(ctx, denied), tenant, parseInputID); !errors.Is(err, paper.ErrNotFound) {
			t.Fatalf("scope %q could read another tenant's parse input: %v", denied, err)
		}
		var visible int
		if err := gatewayDB.QueryRowContext(db.WithTenant(ctx, denied), `SELECT count(*) FROM paper_import_formula_input WHERE run_id=$1`,
			job.RunID).Scan(&visible); err != nil || visible != 0 {
			t.Fatalf("scope %q could read another tenant's formula input: rows=%d err=%v", denied, visible, err)
		}
	}
	assertPaperImportRLSWorker(t, admin, workerDB, objects, gate, job, parseTaskID)
}

func postPaperInputRLSCallbacks(t *testing.T, router http.Handler, job paper.PaperImportJob, ocr workerruntime.Task, historicalModel string) {
	t.Helper()
	login := story056JSON(t, map[string]string{"tenant_code": "demo", "username": auditFixtureOCRWorkerUsername,
		"password": e2ePassword, "client_type": "service"})
	token := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", login, http.StatusOK), "access_token")
	headers := func(taskID, lease, service, instance string) map[string]string {
		return map[string]string{workerruntime.TaskIDHeader: taskID, workerruntime.TaskLeaseHeader: lease,
			workerruntime.WorkerServiceHeader: service, workerruntime.WorkerInstanceIDHeader: instance}
	}
	path := "/api/v1/internal/paper-imports/" + job.ID
	block := paper.PaperImportOCRBlock{SourceID: job.Sources[0].ID, PageNo: 1, BlockID: "q", Text: "1. What is 6 x 7?", Confidence: .99}
	e2ePostJSON(t, router, http.MethodPost, path+"/ocr-result", token,
		story056JSON(t, paper.PaperImportOCRResult{TaskID: ocr.ID, LeaseToken: ocr.LeaseToken, Blocks: []paper.PaperImportOCRBlock{block}}),
		http.StatusAccepted, headers(ocr.ID, ocr.LeaseToken, ocr.WorkerService, ocr.WorkerInstanceID))
	claim := workerruntime.ClaimInput{QueueName: "paper-formula", WorkerService: "ocr-worker", WorkerInstanceID: "paper-input-rls",
		Limit: 1, LeaseSeconds: 300}
	tasks := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/worker/tasks/claim", token,
		story056JSON(t, claim), http.StatusOK)["tasks"].([]any)
	if len(tasks) != 1 || tasks[0].(map[string]any)["source_id"] != job.ID {
		t.Fatalf("want formula task for this import: %+v", tasks)
	}
	task := tasks[0].(map[string]any)
	payload, ok := task["payload"].(map[string]any)
	if !ok {
		t.Fatal("formula task has no payload")
	}
	policy, ok := payload["recognition_policy"].(map[string]any)
	if !ok || policy["version"] != "paper-recognition.v5" || policy["primary_formula_model"] != historicalModel {
		t.Fatalf("formula task lost its historical policy: %+v", policy)
	}
	taskID, lease := e2eString(t, task, "id"), e2eString(t, task, "lease_token")
	result := story056JSON(t, paper.PaperImportFormulaResult{TaskID: taskID, LeaseToken: lease,
		Regions: []paper.PaperImportFormulaRegion{{SourceID: block.SourceID, PageNo: 1, RegionID: "r1", BBox: []float64{0, 0, .2, .2},
			DetectorModel: "PP-DocLayout_plus-L", DetectorConfidence: .75, CropSHA256: strings.Repeat("a", 64),
			ValidationVersion: "latex-structure-render-v2", Status: "review_required", ReasonCodes: []string{"synthetic_review"}}}})
	for range 2 {
		got := e2ePostJSON(t, router, http.MethodPost, path+"/formula-result", token, result, http.StatusAccepted,
			headers(taskID, lease, claim.WorkerService, claim.WorkerInstanceID))
		if got["parse_queued"] != true {
			t.Fatalf("formula receipt lost the parse handoff: %+v", got)
		}
	}
}

func assertPaperImportRLSWorker(t *testing.T, admin, workerDB *sql.DB, objects *files.MemoryObjectStorage, gate paperApplyGateScenario, job paper.PaperImportJob, parseTaskID string) {
	t.Helper()
	// 专门探测正式策略允许的维护路径。领取仍跨租户，首次输入读取、心跳和结算必须切到已领取的租户。
	bookmarkExec(t, admin, `CREATE POLICY paper_import_rls_probe_read ON paper_import_parse_input AS RESTRICTIVE
FOR SELECT TO edugrade_tenant_runtime USING (current_setting('edugrade.tenant_id',true)=tenant_id::text)`)
	bookmarkExec(t, admin, `CREATE FUNCTION paper_import_rls_probe_write() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF current_setting('edugrade.tenant_id',true) IS DISTINCT FROM NEW.tenant_id::text THEN
    RAISE EXCEPTION 'paper import write must inherit the claimed tenant';
  END IF;
  RETURN NEW;
END $$`)
	bookmarkExec(t, admin, `CREATE TRIGGER paper_import_rls_probe_parse BEFORE UPDATE ON agent_worker_task FOR EACH ROW
WHEN (NEW.task_type='paper_parse' AND NEW.status IN ('running','succeeded','failed','dead_letter'))
EXECUTE FUNCTION paper_import_rls_probe_write()`)
	bookmarkExec(t, admin, `CREATE TRIGGER paper_import_rls_probe_dispatch BEFORE UPDATE ON paper_import_run FOR EACH ROW
WHEN (OLD.dispatch_lease_owner IS NOT NULL AND NEW.dispatch_lease_owner IS NULL)
EXECUTE FUNCTION paper_import_rls_probe_write()`)

	const modelName = "synthetic-paper-import-vision"
	parser := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input paper.DocumentParseRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.VisualPages) != 1 ||
			input.ManagedModel == nil || input.ManagedModel.ModelName != modelName {
			t.Errorf("restart did not send the synthetic tenant model and one durable page: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"documents":[],"question_candidates":[{"candidate_id":"q-scope","question_no_raw":"1","question_type":"short_answer","stem":"What is 6 x 7?","score":1,"confidence":0.99}],"answer_candidates":[],"solution_candidates":[],"rubric_candidates":[],"issues":[]}`)
	}))
	defer parser.Close()
	workerStore := paper.NewPostgresStore(workerDB)
	runtime := workerruntime.NewPostgresStore(workerDB)
	// 历史公式输入仍含一张原图。正式解析要求租户视觉模型，夹具只向本地解析桩提供该配置。
	service := paper.NewDocumentImportService(workerStore, files.NewPostgresStore(workerDB), objects, parser.URL, strings.Repeat("t", 32), time.Minute).
		WithModelResolver(func(ctx context.Context, tenantID string) (*paper.DocumentModelConfig, error) {
			scope, ok := db.TenantFromContext(ctx)
			if !ok || scope != gate.TenantID || tenantID != gate.TenantID {
				return nil, errors.New("paper import test model must resolve in the claimed tenant")
			}
			return &paper.DocumentModelConfig{AdapterType: "openai_compatible", BaseURL: "https://paper-import-fixture.invalid/v1",
				APIKey: "synthetic-test-token", ModelName: modelName, ModelVersion: "v1"}, nil
		})
	executor, err := paper.NewParseTaskExecutor(service, runtime, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	maintenance := db.WithTenantMaintenance(ctx)
	tenant := db.WithTenant(ctx, gate.TenantID)
	if worked, err := executor.RunOnce(maintenance); !worked || err != nil {
		t.Fatalf("restart did not parse the durable input: worked=%t err=%v", worked, err)
	}
	finished, err := workerStore.GetPaperImport(tenant, gate.TenantID, job.ID)
	if err != nil || finished.Status != "review_required" || finished.FormulaStatus != "review_required" ||
		len(finished.QuestionCandidates) != 1 || finished.QuestionCandidates[0].CandidateID != "q-scope" {
		t.Fatalf("parse or formula projection was lost: %+v err=%v", finished, err)
	}
	task, err := runtime.Get(tenant, gate.TenantID, parseTaskID)
	if err != nil || task.Status != workerruntime.StatusSucceeded || len(task.Attempts) != 1 || task.Attempts[0].CompletedAt == nil {
		t.Fatalf("successful attempt was not settled: %+v err=%v", task, err)
	}

	// 先让来源读取失败并归还派发租约。补上对象后再次领取，从同一代次重建解析输入。
	pending, err := workerStore.CreatePaperImport(tenant, gate.TenantID, gate.ExamID, gate.UserID,
		paper.CreatePaperImportInput{Subject: "mathematics", Sources: []paper.CreatePaperImportSourceInput{
			{FileAssetID: gate.PaperFileID, DocumentIndex: 0, RoleHint: "question"},
		}})
	if err != nil {
		t.Fatal(err)
	}
	var execution *paper.ParseExecutionError
	if worked, err := executor.RunOnce(maintenance); !worked || !errors.As(err, &execution) ||
		execution.ErrorCode != "paper_import_dispatch_failed" || strings.Contains(err.Error(), "persist dispatch failure") {
		t.Fatalf("expected a scoped dispatch failure: worked=%t err=%v", worked, err)
	}
	var attempts int
	if err := admin.QueryRowContext(ctx, `UPDATE paper_import_run SET dispatch_available_at=now()
WHERE id=$1 AND dispatch_status='failed' AND dispatch_lease_owner IS NULL RETURNING dispatch_attempt_count`, pending.RunID).Scan(&attempts); err != nil || attempts != 1 {
		t.Fatalf("failed dispatch was not returned for retry: attempts=%d err=%v", attempts, err)
	}
	asset, err := files.NewPostgresStore(workerDB).Get(tenant, gate.TenantID, gate.PaperFileID)
	if err != nil {
		t.Fatal(err)
	}
	if err := objects.Put(ctx, asset.StorageBucket, asset.StorageKey, strings.NewReader("x"), 1, asset.ContentType); err != nil {
		t.Fatal(err)
	}
	if worked, err := executor.RunOnce(maintenance); !worked || err != nil {
		t.Fatalf("dispatch did not reconstruct the parse input: worked=%t err=%v", worked, err)
	}
	// 派发已提交后再移除对象，确保失败发生在解析租约内，而不是来源准备阶段。
	if err := objects.Remove(ctx, asset.StorageBucket, asset.StorageKey); err != nil {
		t.Fatal(err)
	}
	if err := admin.QueryRowContext(ctx, `UPDATE agent_worker_task SET max_attempts=1
WHERE paper_import_run_id=$1 AND task_type='paper_parse' AND status='queued' RETURNING id::text`, pending.RunID).Scan(&parseTaskID); err != nil {
		t.Fatal(err)
	}
	if worked, err := executor.RunOnce(maintenance); !worked || !errors.As(err, &execution) ||
		execution.ErrorCode != "paper_parse_failed" || !strings.Contains(err.Error(), "load paper page image") {
		t.Fatalf("expected a scoped parse failure: worked=%t err=%v", worked, err)
	}
	task, err = runtime.Get(tenant, gate.TenantID, parseTaskID)
	if err != nil || (task.Status != workerruntime.StatusFailed && task.Status != workerruntime.StatusDeadLetter) ||
		task.ErrorCode != "paper_parse_failed" || len(task.Attempts) != 1 || task.Attempts[0].CompletedAt == nil {
		t.Fatalf("failed attempt was not settled: %+v err=%v", task, err)
	}
	failed, err := workerStore.GetPaperImport(tenant, gate.TenantID, pending.ID)
	if err != nil || failed.Status != "failed" || failed.ErrorCode != "ai_parse_failed" {
		t.Fatalf("terminal job state was not projected: %+v err=%v", failed, err)
	}
}

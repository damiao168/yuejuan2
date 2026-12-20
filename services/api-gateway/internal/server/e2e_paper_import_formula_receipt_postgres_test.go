package server

import (
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestPaperImportFormulaReceiptWithPostgresTestDatabase(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	fixture := newPaperImportReceiptFixture(t, dsn, true)
	job, ocr, router, token := fixture.Job, fixture.OCR, fixture.Router, fixture.Token
	ctx, db, runtime := t.Context(), fixture.Gate.DB, fixture.Gate.Runtime
	path := "/api/v1/internal/paper-imports/" + job.ID
	ocrHeaders := map[string]string{workerruntime.TaskIDHeader: ocr.ID, workerruntime.TaskLeaseHeader: ocr.LeaseToken,
		workerruntime.WorkerServiceHeader: ocr.WorkerService, workerruntime.WorkerInstanceIDHeader: ocr.WorkerInstanceID}
	block := paper.PaperImportOCRBlock{SourceID: job.Sources[0].ID, PageNo: 1, BlockID: "b", Text: "1. Find x", Confidence: .99}
	e2ePostJSON(t, router, http.MethodPost, path+"/ocr-result", token, story056JSON(t,
		paper.PaperImportOCRResult{TaskID: ocr.ID, LeaseToken: ocr.LeaseToken, Blocks: []paper.PaperImportOCRBlock{block}}), http.StatusAccepted, ocrHeaders)
	claim := workerruntime.ClaimInput{QueueName: "paper-formula", WorkerService: "ocr-worker", WorkerInstanceID: "formula-receipt", Limit: 1, LeaseSeconds: 300}
	tasks := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/worker/tasks/claim", token, story056JSON(t, claim), http.StatusOK)["tasks"].([]any)
	if len(tasks) != 1 || tasks[0].(map[string]any)["source_id"] != job.ID {
		t.Fatalf("expected one formula task for this import: %+v", tasks)
	}
	task := tasks[0].(map[string]any)
	taskID, lease := e2eString(t, task, "id"), e2eString(t, task, "lease_token")
	headers := map[string]string{workerruntime.TaskIDHeader: taskID, workerruntime.TaskLeaseHeader: lease,
		workerruntime.WorkerServiceHeader: claim.WorkerService, workerruntime.WorkerInstanceIDHeader: claim.WorkerInstanceID}
	region := paper.PaperImportFormulaRegion{SourceID: job.Sources[0].ID, PageNo: 1, RegionID: "r1", BBox: []float64{0, 0, .2, .2},
		DetectorModel: "PP-DocLayout_plus-L", DetectorConfidence: .75, CropSHA256: strings.Repeat("a", 64),
		ValidationVersion: "latex-structure-render-v2", Status: "review_required", ReasonCodes: []string{"synthetic_review"}}
	input := paper.PaperImportFormulaResult{TaskID: taskID, LeaseToken: lease, DurationMS: 14, Regions: []paper.PaperImportFormulaRegion{region}}
	post := func(t *testing.T, body paper.PaperImportFormulaResult, status int) map[string]any {
		t.Helper()
		return e2ePostJSON(t, router, http.MethodPost, path+"/formula-result", token, story056JSON(t, body), status, headers)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	assertHandoff := func(wantStatus string, count int) {
		t.Helper()
		var status string
		var inputs, tasks, audit int
		err := db.QueryRowContext(ctx, `SELECT f.status,
 (SELECT count(*) FROM paper_import_parse_input WHERE run_id=f.run_id),
 (SELECT count(*) FROM agent_worker_task WHERE paper_import_run_id=f.run_id AND task_type='paper_parse'),
 (SELECT count(*) FROM audit_log WHERE tenant_id=f.tenant_id AND target_id=f.paper_import_id AND action='paper.import_formula_completed')
 FROM paper_import_formula_input f WHERE f.run_id=$1`, job.RunID).Scan(&status, &inputs, &tasks, &audit)
		if err != nil || status != wantStatus || inputs != count || tasks != count || audit != count {
			t.Fatalf("formula status=%s inputs=%d tasks=%d audits=%d err=%v", status, inputs, tasks, audit, err)
		}
	}
	// 即使两个阶段使用同一服务账号和导入 ID，OCR 的成功租约也不能签发公式正文。
	e2ePostJSON(t, router, http.MethodPost, path+"/formula-result", token, story056JSON(t, input), http.StatusForbidden, ocrHeaders)
	for action, body := range map[string]any{
		"complete": workerruntime.CompleteInput{LeaseToken: lease, ResultSchemaVersion: "generic", Result: map[string]any{"ok": true}},
		"fail":     workerruntime.FailInput{LeaseToken: lease, ErrorCode: "synthetic", Retryable: true},
	} {
		got := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/worker/tasks/"+taskID+"/"+action, token, story056JSON(t, body), http.StatusConflict, headers)
		if got["error"].(map[string]any)["code"] != "worker_source_activation_required" {
			t.Fatalf("generic %s bypassed source: %+v", action, got)
		}
	}
	// 迫使结果合并后的解析任务入队失败，验证原租约、公式证据和解析输入同时回滚。
	exec(`CREATE FUNCTION reject_formula_handoff() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'synthetic formula handoff failure'; END $$`)
	exec(`CREATE TRIGGER reject_formula_handoff BEFORE INSERT ON agent_worker_task
FOR EACH ROW WHEN (NEW.task_type='paper_parse') EXECUTE FUNCTION reject_formula_handoff()`)
	post(t, input, http.StatusInternalServerError)
	assertHandoff("pending", 0)
	before, err := runtime.Get(ctx, job.TenantID, taskID)
	if err != nil || before.Status != workerruntime.StatusLeased || before.LeaseToken != lease || len(before.Attempts) != 1 || before.Attempts[0].CompletedAt != nil {
		t.Fatalf("failed handoff consumed lease: %+v %v", before, err)
	}
	exec(`DROP TRIGGER reject_formula_handoff ON agent_worker_task`)
	receipts := make([]map[string]any, 2)
	t.Run("concurrent formula results", func(t *testing.T) {
		for i, name := range []string{"first", "second"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				receipts[i] = post(t, input, http.StatusAccepted)
			})
		}
	})
	want := map[string]any{"accepted": true, "parse_queued": true}
	if !reflect.DeepEqual(receipts[0], want) || !reflect.DeepEqual(receipts[1], want) {
		t.Fatalf("unexpected formula receipts: %+v", receipts)
	}
	assertHandoff("review_required", 1)
	exec(`UPDATE paper_import_job SET status='review_required' WHERE id=$1`, job.ID)
	exec(`UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, taskID)
	replay := input
	replay.DurationMS++
	post(t, replay, http.StatusAccepted)
	other := maps.Clone(headers)
	other[workerruntime.WorkerInstanceIDHeader] = "another-worker"
	e2ePostJSON(t, router, http.MethodPost, path+"/formula-result", token, story056JSON(t, replay), http.StatusForbidden, other)
	changed := replay
	changed.Regions = slices.Clone(input.Regions)
	changed.Regions[0].DetectorConfidence = .6
	post(t, changed, http.StatusConflict)
	saved, err := runtime.Get(ctx, job.TenantID, taskID)
	if err != nil || saved.ResultSchemaVersion != "paper-import-formula-result-v3" || saved.Status != workerruntime.StatusSucceeded ||
		saved.Revision != before.Revision+1 || saved.DurationMS != input.DurationMS || saved.Result["lease_token"] != nil {
		t.Fatalf("unexpected saved receipt: %+v %v", saved, err)
	}
	// v2 的任务和业务表都保存过原正文。两处吻合时可以重放；只有通用任务回执时不能宣称已排队。
	original := story056JSON(t, input)
	var legacy map[string]any
	if err = json.Unmarshal([]byte(original), &legacy); err != nil {
		t.Fatal(err)
	}
	const version = "paper-import-formula-result-v2"
	hash, err := workerruntime.ResultPayloadHash(version, legacy)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE agent_worker_task SET result=$2::jsonb,result_schema_version=$3,result_payload_hash=$4 WHERE id=$1`, taskID, original, version, hash)
	exec(`UPDATE paper_import_formula_input SET result=$2::jsonb WHERE run_id=$1`, job.RunID, original)
	post(t, replay, http.StatusAccepted)
	post(t, changed, http.StatusConflict)
	exec(`UPDATE paper_import_formula_input SET result=NULL WHERE run_id=$1`, job.RunID)
	post(t, replay, http.StatusConflict)
	assertHandoff("review_required", 1)
}

package server

import (
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"

	"github.com/google/uuid"
)

func TestPaperImportDecodeReceiptReplaysOriginalWorkerWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for paper decode receipt test")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)
	ctx := t.Context()
	tenantID, actorID, examID, fileID := seedPaperImportReceiptExam(t, db)
	store := paper.NewPostgresStore(db)
	job, err := store.CreatePaperImport(ctx, tenantID, examID, actorID, paper.CreatePaperImportInput{
		Subject: "mathematics", Sources: []paper.CreatePaperImportSourceInput{{FileAssetID: fileID, DocumentIndex: 0, RoleHint: "question"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sourceID := job.Sources[0].ID
	err = store.QueuePaperImportDecode(ctx, tenantID, job, actorID, []paper.PaperImportOCRAsset{{
		SourceID: sourceID, DocumentIndex: 0, RoleHint: "question", FileAssetID: fileID, ContentType: "image/png",
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	router := e2ePostgresRouter(db)
	worker := auth.LocalWorkerInput{Username: "paper_decode_receipt_worker", Password: "SyntheticPaperReceipt321!", RoleCode: auth.RolePageProcessingWorker}
	if err = auth.NewPostgresStore(db).ProvisionLocalWorkers(ctx, []auth.LocalWorkerInput{worker}); err != nil {
		t.Fatal(err)
	}
	login := story056JSON(t, map[string]string{"tenant_code": "platform", "username": worker.Username, "password": worker.Password, "client_type": "service"})
	token := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", login, http.StatusOK), "access_token")
	const workerService, workerInstance = "page-processing", "paper-decode-receipt"
	claim := story056JSON(t, workerruntime.ClaimInput{QueueName: "page-processing", WorkerService: workerService, WorkerInstanceID: workerInstance, Limit: 1, LeaseSeconds: 300})
	tasks := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/worker/tasks/claim", token, claim, http.StatusOK)["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("expected one decode task, got %+v", tasks)
	}
	claimed := tasks[0].(map[string]any)
	if claimed["source_id"] != job.ID || claimed["task_type"] != "layout" {
		t.Fatalf("claimed unrelated task: %+v", claimed)
	}
	taskID, lease := e2eString(t, claimed, "id"), e2eString(t, claimed, "lease_token")
	headers := map[string]string{
		workerruntime.TaskIDHeader: taskID, workerruntime.TaskLeaseHeader: lease,
		workerruntime.WorkerServiceHeader: workerService, workerruntime.WorkerInstanceIDHeader: workerInstance,
	}
	var input = paper.PaperImportDecodeResult{
		TaskID: taskID, LeaseToken: lease, DurationMS: 20,
		Pages: []paper.PaperImportDecodedPage{{Role: "question", SourceID: sourceID, DocumentIndex: 0, PageNo: 1, FileAssetID: fileID, SHA256: strings.Repeat("a", 64), Width: 420, Height: 600}},
	}
	path := "/api/v1/internal/paper-imports/" + job.ID
	post := func(path, body string, want int, requestHeaders map[string]string) map[string]any {
		t.Helper()
		return e2ePostJSON(t, router, http.MethodPost, path, token, body, want, requestHeaders)
	}
	for method, payload := range map[string]any{
		"complete": workerruntime.CompleteInput{LeaseToken: lease, ResultSchemaVersion: "unverified-v1", Result: map[string]any{"ok": true}},
		"fail":     workerruntime.FailInput{LeaseToken: lease, Retryable: true, ErrorCode: "synthetic_decode_failure"},
	} {
		out := post("/api/v1/internal/worker/tasks/"+taskID+"/"+method, story056JSON(t, payload), http.StatusConflict, headers)
		if out["error"].(map[string]any)["code"] != "worker_source_activation_required" {
			t.Fatalf("generic %s did not require source adapter: %+v", method, out)
		}
	}
	wrongBody := input
	wrongBody.TaskID = uuid.NewString()
	post(path+"/decode-result", story056JSON(t, wrongBody), http.StatusForbidden, headers)
	post(path+"/failure", story056JSON(t, paper.PaperImportRuntimeFailure{
		TaskID: taskID, LeaseToken: "different-lease", ErrorCode: "synthetic_decode_failure",
	}), http.StatusForbidden, headers)

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// 解析输入插入失败时，来源状态和这次租约仍应原样，随后可提交同一份正文。
	exec(`CREATE FUNCTION reject_paper_decode_projection() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'synthetic decode projection failure'; END $$`)
	exec(`CREATE TRIGGER reject_paper_decode_projection BEFORE INSERT ON paper_import_parse_input
FOR EACH ROW EXECUTE FUNCTION reject_paper_decode_projection()`)
	originalBody := story056JSON(t, input)
	post(path+"/decode-result", originalBody, http.StatusInternalServerError, headers)
	runtime := workerruntime.NewPostgresStore(db)
	before, err := runtime.Get(ctx, tenantID, taskID)
	var sourceStatus string
	sourceErr := db.QueryRowContext(ctx, `SELECT processing_status FROM paper_import_source WHERE tenant_id=$1 AND id=$2`, tenantID, sourceID).Scan(&sourceStatus)
	if err != nil || sourceErr != nil || before.Status != workerruntime.StatusLeased || before.LeaseToken != lease || sourceStatus == "processed" ||
		len(before.Attempts) != 1 || before.Attempts[0].CompletedAt != nil {
		t.Fatalf("failed projection consumed lease or changed source: task=%+v source=%s errs=%v/%v", before, sourceStatus, err, sourceErr)
	}
	exec(`DROP TRIGGER reject_paper_decode_projection ON paper_import_parse_input`)
	if got := post(path+"/decode-result", originalBody, http.StatusOK, headers); got["accepted"] != true {
		t.Fatalf("missing original receipt: %+v", got)
	}
	receipt, err := runtime.Get(ctx, tenantID, taskID)
	if err != nil || receipt.Status != workerruntime.StatusSucceeded || receipt.ResultSchemaVersion != "paper-import-decode-result-v4" ||
		receipt.Result["lease_token"] != nil || receipt.DurationMS != input.DurationMS || receipt.Revision != before.Revision+1 {
		t.Fatalf("unexpected saved receipt: %+v err=%v", receipt, err)
	}

	exec(`UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, taskID)
	exec(`UPDATE paper_import_job SET status='review_required' WHERE id=$1`, job.ID)
	exec(`UPDATE paper_import_source SET updated_at='2000-01-01T00:00:00Z' WHERE id=$1`, sourceID)
	replay := input
	replay.DurationMS++
	replayBody := story056JSON(t, replay)
	if got := post(path+"/decode-result", replayBody, http.StatusOK, headers); got["accepted"] != true {
		t.Fatalf("expired original lease did not replay: %+v", got)
	}
	wrongOwner := maps.Clone(headers)
	wrongOwner[workerruntime.WorkerInstanceIDHeader] = "another-worker"
	post(path+"/decode-result", replayBody, http.StatusForbidden, wrongOwner)
	post(path+"/failure", story056JSON(t, paper.PaperImportRuntimeFailure{
		TaskID: taskID, LeaseToken: lease, ErrorCode: "synthetic_decode_failure",
	}), http.StatusForbidden, headers)

	changed := replay
	changed.Pages = append([]paper.PaperImportDecodedPage(nil), replay.Pages...)
	changed.Pages[0].Width++
	changedBody := story056JSON(t, changed)
	assertConflict := func() {
		t.Helper()
		out := post(path+"/decode-result", changedBody, http.StatusConflict, headers)
		if out["error"].(map[string]any)["code"] != "paper_import_worker_result_conflict" {
			t.Fatalf("changed evidence did not conflict with the receipt: %+v", out)
		}
	}
	assertConflict()

	// 旧网关已保存的 v3 指纹绑定原耗时。以原始正文模拟该持久格式，再测试新网关只读回放。
	var legacy map[string]any
	if err = json.Unmarshal([]byte(originalBody), &legacy); err != nil {
		t.Fatal(err)
	}
	const legacyVersion = "paper-import-decode-result-v3"
	legacyHash, err := workerruntime.ResultPayloadHash(legacyVersion, legacy)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE agent_worker_task SET result=$2::jsonb,result_schema_version=$3,result_payload_hash=$4 WHERE id=$1`,
		taskID, originalBody, legacyVersion, legacyHash)
	if got := post(path+"/decode-result", replayBody, http.StatusOK, headers); got["accepted"] != true {
		t.Fatalf("legacy exact evidence failed to replay: %+v", got)
	}
	assertConflict()

	var parseInputs, parseTasks int
	var untouched bool
	if err = db.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM paper_import_parse_input WHERE run_id=$1),
 (SELECT count(*) FROM agent_worker_task WHERE paper_import_run_id=$1 AND task_type='paper_parse'),
 (SELECT updated_at='2000-01-01T00:00:00Z'::timestamptz FROM paper_import_source WHERE id=$2)`, job.RunID, sourceID).
		Scan(&parseInputs, &parseTasks, &untouched); err != nil || parseInputs != 1 || parseTasks != 1 || !untouched {
		t.Fatalf("replay wrote source or requeued parse: inputs=%d tasks=%d untouched=%t err=%v", parseInputs, parseTasks, untouched, err)
	}
	saved, err := runtime.Get(ctx, tenantID, taskID)
	if err != nil || saved.ResultPayloadHash != legacyHash || saved.ResultSchemaVersion != legacyVersion ||
		saved.Revision != receipt.Revision || saved.DurationMS != receipt.DurationMS {
		t.Fatalf("replay replaced original receipt: %+v err=%v", saved, err)
	}
}

func seedPaperImportReceiptExam(t *testing.T, db *sql.DB) (tenantID, actorID, examID, fileID string) {
	t.Helper()
	ctx := t.Context()
	err := db.QueryRowContext(ctx, `WITH actor AS (
 SELECT u.tenant_id,u.id FROM app_user u JOIN tenant t ON t.id=u.tenant_id WHERE t.code='demo' AND u.username='teacher'
), school_row AS (
 INSERT INTO school(tenant_id,name,code,status) SELECT tenant_id,'Synthetic decode receipt',$1,'active' FROM actor RETURNING tenant_id,id
), exam_row AS (
 INSERT INTO exam(tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
 SELECT a.tenant_id,s.id,'Synthetic decode receipt','mathematics','quiz',1,'draft','ai_assisted','manual_after_confirmation',a.id
 FROM actor a JOIN school_row s USING (tenant_id) RETURNING tenant_id,id,created_by
), file_row AS (
 INSERT INTO file_asset(tenant_id,exam_id,owner_type,owner_id,original_name,content_type,size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by)
 SELECT tenant_id,id,'exam',id,'synthetic.png','image/png',1,repeat('a',64),'synthetic',$1,'tenant',created_by FROM exam_row RETURNING id
)
SELECT e.tenant_id::text,e.created_by::text,e.id::text,f.id::text FROM exam_row e CROSS JOIN file_row f`, uuid.NewString()).Scan(&tenantID, &actorID, &examID, &fileID)
	if err != nil {
		t.Fatal(err)
	}
	return tenantID, actorID, examID, fileID
}

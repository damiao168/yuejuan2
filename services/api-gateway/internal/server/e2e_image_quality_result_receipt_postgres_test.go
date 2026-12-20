package server

import (
	"maps"
	"net/http"
	"os"
	"reflect"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/imagequality"
	"edugrade-enterprise/services/api-gateway/internal/submission"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestImageQualityResultReceiptWithPostgres(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)
	e2eActivatePostgresDemoUsers(t, db, []string{"tenant_admin"})
	// 保留管理员连接用于注入故障和读回事务。正式路由必须用受 RLS 限制的运行角色。
	router := e2ePostgresRLSRouter(panelRoleRLSPostgresDB(t, db, dsn), maintenanceRLSFixturePool(t, db, dsn))
	admin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	fixture := e2eCreateStory056AcceptanceFixture(t, db, router, admin, "quality-result-receipt", 1)
	worker := e2eImageQualityWorkerToken(t, db, router)
	ctx := t.Context()
	submissions := submission.NewPostgresStore(db)
	item, err := submissions.Create(ctx, fixture.TenantID, fixture.ExamID, fixture.AdminID, submission.CreateSubmissionInput{
		StudentID: fixture.StudentIDs[0], SourceType: "scanner_upload", ExpectedPageCount: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	page, err := submissions.AddPage(ctx, fixture.TenantID, item.ID, fixture.AdminID, submission.AddPageInput{
		FileAssetID: fixture.PaperFileAssetID, PageNo: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := files.NewPostgresStore(db).Create(ctx, files.CreateAssetInput{
		TenantID: fixture.TenantID, ExamID: fixture.ExamID, SubmissionID: item.ID,
		OwnerType: "submission_page_normalized", OwnerID: page.ID, OriginalName: "normalized.png",
		ContentType: "image/png", SizeBytes: 1, HashSHA256: "sha256:quality-receipt-normalized",
		StorageBucket: "test", StorageKey: "quality-receipt/normalized.png", Visibility: "private", UploadedBy: fixture.AdminID,
	})
	if err != nil {
		t.Fatal(err)
	}
	queued := e2ePostJSON(t, router, http.MethodPost, "/api/v1/submissions/"+item.ID+"/run-quality-check", admin, "", http.StatusAccepted)
	runID := e2eString(t, queued["runs"].([]any)[0].(map[string]any), "id")
	claim := e2eDecodeImageQualityClaim(t, e2eImageQualityClaim(ctx, router, worker, "generic"))
	if len(claim.Tasks) != 1 || claim.Tasks[0].SourceID != runID {
		t.Fatalf("unexpected claim: %+v", claim)
	}
	task := claim.Tasks[0]
	headers := map[string]string{workerruntime.TaskIDHeader: task.ID, workerruntime.TaskLeaseHeader: task.LeaseToken,
		workerruntime.WorkerServiceHeader: task.WorkerService, workerruntime.WorkerInstanceIDHeader: task.WorkerInstanceID}
	input := imagequality.ResultInput{LeaseToken: task.LeaseToken, AttemptNo: task.AttemptCount, ResultVersion: "receipt-v1",
		ProcessingStatus: imagequality.ProcessingCompleted, QualityStatus: imagequality.QualityFailed,
		NormalizedFileAssetID: normalized.ID, QualityReport: map[string]any{"blur": 0.8}}
	path := "/api/v1/internal/image-quality/runs/" + runID + "/result"
	post := func(t *testing.T, input imagequality.ResultInput, status int) map[string]any {
		t.Helper()
		return e2ePostJSON(t, router, http.MethodPost, path, worker, story056JSON(t, input), status, headers)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	readFacts := func() string {
		t.Helper()
		var facts string
		if err := db.QueryRowContext(ctx, `
SELECT jsonb_build_array(r.processing_status,p.quality_status,p.latest_quality_run_id,p.updated_at,w.status,w.revision,w.result,
 (SELECT count(*) FROM audit_log a WHERE a.tenant_id=r.tenant_id AND a.target_id=r.id AND a.action='image_quality.result_submitted'))::text
FROM submission_page_quality_run r
JOIN submission_page p ON p.tenant_id=r.tenant_id AND p.id=r.submission_page_id
JOIN agent_worker_task w ON w.tenant_id=r.tenant_id AND w.id=$2::uuid
WHERE r.tenant_id=$3::uuid AND r.id=$1::uuid`, runID, task.ID, fixture.TenantID).Scan(&facts); err != nil {
			t.Fatal(err)
		}
		return facts
	}
	// 在来源、页面及运行时主记录均已写入后，让 attempt 写入失败，检验任一步都不会留下半完成结果。
	before := readFacts()
	exec(`CREATE FUNCTION reject_quality_receipt_attempt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'synthetic quality attempt failure'; END $$`)
	exec(`CREATE TRIGGER reject_quality_receipt_attempt BEFORE UPDATE ON agent_worker_task_attempt
FOR EACH ROW WHEN (NEW.status='succeeded') EXECUTE FUNCTION reject_quality_receipt_attempt()`)
	post(t, input, http.StatusInternalServerError)
	if got := readFacts(); got != before {
		t.Fatalf("failed completion changed facts: %s -> %s", before, got)
	}
	exec(`DROP TRIGGER reject_quality_receipt_attempt ON agent_worker_task_attempt`)
	var responses [2]map[string]any
	t.Run("concurrent", func(t *testing.T) {
		for i, label := range []string{"first", "second"} {
			t.Run(label, func(t *testing.T) {
				t.Parallel()
				responses[i] = post(t, input, http.StatusOK)
			})
		}
	})
	if !reflect.DeepEqual(responses[0], responses[1]) {
		t.Fatalf("concurrent completion returned different results: %+v", responses)
	}
	result := responses[0]["run"].(map[string]any)
	if result["id"] != runID || result["quality_status"] != imagequality.QualityFailed || result["normalized_file_asset_id"] != normalized.ID {
		t.Fatalf("unexpected completion result: %+v", result)
	}
	var audits int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE tenant_id=$1 AND target_id=$2 AND action='image_quality.result_submitted'`, fixture.TenantID, runID).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("quality result audits=%d err=%v", audits, err)
	}
	exec(`UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, task.ID)
	stored, err := workerruntime.NewPostgresStore(db).Get(ctx, fixture.TenantID, task.ID)
	if err != nil || stored.ResultSchemaVersion != "image-quality-result.v2" {
		t.Fatalf("expected stored quality receipt (version %q): %v", stored.ResultSchemaVersion, err)
	}
	legacy := maps.Clone(stored.Result)
	delete(legacy, "source_result_hash")
	delete(legacy, "response_json")
	const legacyVersion = "image-quality-result.v1"
	legacyHash, err := workerruntime.ResultPayloadHash(legacyVersion, legacy)
	if err != nil {
		t.Fatal(err)
	}
	const updateReceipt = `UPDATE agent_worker_task SET result=$2::jsonb,result_schema_version=$3,result_payload_hash=$4 WHERE id=$1`
	exec(updateReceipt, task.ID, story056JSON(t, legacy), legacyVersion, legacyHash)
	if replay := post(t, input, http.StatusOK); !reflect.DeepEqual(replay, responses[0]) {
		t.Fatalf("legacy replay did not reconstruct its original outcome: %+v", replay)
	}
	exec(updateReceipt, task.ID, story056JSON(t, stored.Result), stored.ResultSchemaVersion, stored.ResultPayloadHash)
	exec(`UPDATE file_asset SET deleted_at=now() WHERE id=$1`, normalized.ID)
	exec(`UPDATE submission_page_quality_run SET normalized_file_asset_id=NULL, quality_report='{}' WHERE id=$1`, runID)
	accepted := readFacts()
	if got := post(t, input, http.StatusOK); !reflect.DeepEqual(got, responses[0]) {
		t.Fatalf("replay did not return the first result: %+v", got)
	}
	changed := input
	changed.QualityReport = map[string]any{"blur": 0.7}
	post(t, changed, http.StatusConflict)
	changed = input
	changed.LeaseToken = "mismatched-body-lease"
	post(t, changed, http.StatusConflict)
	otherWorker := maps.Clone(headers)
	otherWorker[workerruntime.WorkerInstanceIDHeader] = "unrelated-worker"
	e2ePostJSON(t, router, http.MethodPost, path, worker, story056JSON(t, input), http.StatusForbidden, otherWorker)
	if got := readFacts(); got != accepted {
		t.Fatalf("receipt replay changed facts: %s -> %s", accepted, got)
	}
}

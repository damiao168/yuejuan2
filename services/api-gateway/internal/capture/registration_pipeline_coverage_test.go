package capture

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"

	"github.com/google/uuid"
)

type captureRegistrationFixture struct {
	ctx                                              context.Context
	db                                               *sql.DB
	runtime                                          *workerruntime.PostgresStore
	mux                                              *http.ServeMux
	audit                                            *collectionAuditRecorder
	tenant, exam, actor, batch, page, submissionPage string
	submission, question, template, templateHash     string
	source, sourceHash                               string
}

func newCaptureRegistrationFixture(t *testing.T) captureRegistrationFixture {
	t.Helper()
	ctx, db := captureRecoveryRemediationDB(t)
	f := captureRegistrationFixture{
		ctx: ctx, db: db, runtime: workerruntime.NewPostgresStore(db), mux: http.NewServeMux(), audit: &collectionAuditRecorder{},
		tenant: uuid.NewString(), exam: uuid.NewString(), actor: uuid.NewString(),
		batch: uuid.NewString(), page: uuid.NewString(), submissionPage: uuid.NewString(),
		submission: uuid.NewString(), question: uuid.NewString(), template: uuid.NewString(),
		templateHash: strings.Repeat("a", 64), source: uuid.NewString(), sourceHash: strings.Repeat("b", 64),
	}
	for _, table := range []string{
		"submission_page", "file_asset", "exam_paper", "answer_sheet_template", "exam_answer_sheet_template_binding",
		"exam_answer_sheet_template_binding_revision", "answer_sheet_print_sheet", "page_template_match_run",
		"page_registration_correction", "question", "answer_segment",
	} {
		f.exec(t, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)")
	}
	paper, templateAsset, file := uuid.NewString(), uuid.NewString(), uuid.NewString()
	f.exec(t, `INSERT INTO capture_batch(id,tenant_id,exam_id,name,source_type,operator_id,status)
VALUES ($1,$2,$3,'synthetic registration','web_upload',$4,'processing')`, f.batch, f.tenant, f.exam, f.actor)
	f.exec(t, `INSERT INTO capture_file(id,tenant_id,capture_batch_id,file_asset_id,original_name,content_type,sha256,byte_size,page_count,idempotency_key,uploaded_by,status)
VALUES ($1,$2,$3,$4,'synthetic.png','image/png',$5,64,1,'source',$6,'completed')`, file, f.tenant, f.batch, f.source, f.sourceHash, f.actor)
	f.exec(t, `INSERT INTO submission(id,tenant_id,exam_id,source_type,status,identity_status,expected_page_count,actual_page_count,quality_status,collected_by)
VALUES ($1,$2,$3,'image_upload','pages_uploaded','matched',1,1,'passed',$4)`, f.submission, f.tenant, f.exam, f.actor)
	f.asset(t, f.source, "submission_page_normalized", f.submissionPage, f.sourceHash)
	f.asset(t, templateAsset, "exam_paper", paper, f.templateHash)
	f.exec(t, `INSERT INTO submission_page(id,tenant_id,submission_id,file_asset_id,normalized_file_asset_id,page_no,status,quality_status)
VALUES ($1,$2,$3,$4,$4,1,'accepted','passed')`, f.submissionPage, f.tenant, f.submission, f.source)
	f.exec(t, `INSERT INTO capture_page(id,tenant_id,capture_batch_id,capture_file_id,source_index,submission_id,submission_page_id,assigned_page_no,sequence_no,decoded_file_asset_id,status,revision)
VALUES ($1,$2,$3,$4,1,$5,$6,1,1,$7,'normalized',3)`, f.page, f.tenant, f.batch, file, f.submission, f.submissionPage, f.source)
	f.exec(t, `INSERT INTO exam_paper(id,tenant_id,exam_id,file_asset_id,version_no,status,uploaded_by)
VALUES ($1,$2,$3,$4,1,'active',$5)`, paper, f.tenant, f.exam, templateAsset, f.actor)
	f.exec(t, `INSERT INTO answer_sheet_template(id,tenant_id,exam_id,exam_paper_id,version_no,name,status,page_count,layout,content_hash,created_by)
VALUES ($1,$2,$3,$4,1,'synthetic template','locked',1,'{"pages":[{"page_no":1,"width":420,"height":600}]}',$5,$6)`, f.template, f.tenant, f.exam, paper, f.templateHash, f.actor)
	f.exec(t, `INSERT INTO question(id,tenant_id,exam_id,question_no,question_type,score,sort_order,status)
VALUES ($1,$2,$3,'1','short_answer',5,1,'active')`, f.question, f.tenant, f.exam)

	h := NewHandler(NewPostgresStore(db), files.NewPostgresStore(db), nil, f.runtime, f.audit)
	f.mux.HandleFunc("POST /api/v1/submissions/{id}/process-pages", h.ProcessSubmissionPages)
	f.mux.HandleFunc("POST /api/v1/internal/page-template-match-runs/{runId}/result", h.CompleteTemplateMatch)
	f.mux.HandleFunc("POST /api/v1/internal/page-template-match-runs/{runId}/fail", h.FailTemplateMatch)
	f.mux.HandleFunc("POST /api/v1/internal/page-registration-runs/{runId}/result", h.CompleteRegistration)
	f.mux.HandleFunc("POST /api/v1/internal/page-registration-runs/{runId}/fail", h.FailRegistration)
	f.mux.HandleFunc("POST /api/v1/page-registration-runs/{id}/confirm", h.ConfirmRegistration)
	f.mux.HandleFunc("GET /api/v1/page-registration-runs/{id}/correction-context", h.GetRegistrationCorrectionContext)
	f.mux.HandleFunc("POST /api/v1/page-registration-runs/{id}/corrections", h.CreateRegistrationCorrection)
	f.mux.HandleFunc("GET /api/v1/page-registration-corrections/{id}", h.GetRegistrationCorrection)
	f.mux.HandleFunc("POST /api/v1/page-registration-corrections/{id}/preview", h.PreviewRegistrationCorrection)
	f.mux.HandleFunc("POST /api/v1/internal/page-registration-corrections/{id}/result", h.CompleteRegistrationCorrection)
	f.mux.HandleFunc("POST /api/v1/internal/page-registration-corrections/{id}/failure", h.FailRegistrationCorrection)
	return f
}

func (f captureRegistrationFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.db.ExecContext(f.ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}

func (f captureRegistrationFixture) asset(t *testing.T, id, ownerType, ownerID, hash string) {
	t.Helper()
	f.exec(t, `INSERT INTO file_asset(id,tenant_id,exam_id,submission_id,owner_type,owner_id,original_name,content_type,size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by)
VALUES ($1,$2,$3,$4,$5,$6,'synthetic.png','image/png',64,$7,'synthetic',$1::uuid::text,'private',$8)`,
		id, f.tenant, f.exam, f.submission, ownerType, ownerID, hash, f.actor)
}

func (f captureRegistrationFixture) request(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	response := httptest.NewRecorder()
	f.mux.ServeHTTP(response, r.WithContext(auth.WithUser(f.ctx, auth.User{TenantID: f.tenant, ID: f.actor})))
	return response
}

func (f captureRegistrationFixture) claim(t *testing.T, taskID string) workerruntime.Task {
	t.Helper()
	tasks, err := f.runtime.Claim(f.ctx, f.tenant, workerruntime.ClaimInput{
		QueueName: "page-processing", WorkerService: "page-processing", WorkerInstanceID: "synthetic", Limit: 1, LeaseSeconds: 300,
	})
	if err != nil || len(tasks) != 1 || tasks[0].ID != taskID {
		t.Fatalf("claim task %s: %+v, %v", taskID, tasks, err)
	}
	return tasks[0]
}

func (f captureRegistrationFixture) queueTemplateMatch(t *testing.T) (string, workerruntime.Task) {
	t.Helper()
	path := "/api/v1/submissions/" + f.submission + "/process-pages"
	queued := captureWorkflowJSON[struct{ Runs []RegistrationRun }](t, f.request(t, "POST", path, ""), http.StatusAccepted)
	if len(queued.Runs) != 0 {
		t.Fatalf("visual page number must be resolved before registration: %+v", queued)
	}
	var run, task string
	if err := f.db.QueryRowContext(f.ctx, `SELECT id::text,runtime_task_id::text FROM page_template_match_run
WHERE tenant_id=$1 AND capture_page_id=$2 AND processing_status='processing'`, f.tenant, f.page).Scan(&run, &task); err != nil {
		t.Fatal(err)
	}
	return "/api/v1/internal/page-template-match-runs/" + run, f.claim(t, task)
}

func TestCapturePostgresRegistrationPipelineRejectsOldLeaseAndKeepsAcceptedEvidence(t *testing.T) {
	f := newCaptureRegistrationFixture(t)
	matchPath, matchTask := f.queueTemplateMatch(t)
	match := TemplateMatchResultInput{
		TaskID: matchTask.ID, LeaseToken: "wrong-lease", ResultVersion: "fixture-v1",
		Decision: "matched", SelectedTemplateID: f.template, SelectedTemplateContentHash: f.templateHash, Score: .95, Margin: .16,
		Candidates: []map[string]any{{"template_id": f.template, "template_content_hash": f.templateHash, "template_page_index": 1, "geometry_passed": true, "score": .95}},
	}
	// 旧租约不能写入模板绑定或建立后续配准任务。
	requireCaptureWorkflowError(t, f.request(t, "POST", matchPath+"/result", captureWorkflowBody(t, match)), http.StatusConflict, "capture_worker_lease_invalid")
	var pageStatus string
	var bindings, runs, pageRevision int
	if err := f.db.QueryRowContext(f.ctx, `SELECT status,revision,
 (SELECT count(*) FROM exam_answer_sheet_template_binding), (SELECT count(*) FROM page_registration_run)
FROM capture_page WHERE tenant_id=$1 AND id=$2`, f.tenant, f.page).Scan(&pageStatus, &pageRevision, &bindings, &runs); err != nil || pageStatus != "page_matching" || pageRevision != 3 || bindings != 0 || runs != 0 {
		t.Fatalf("rejected matching left tentative writes: page=%s/%d bindings=%d runs=%d err=%v", pageStatus, pageRevision, bindings, runs, err)
	}
	match.LeaseToken = matchTask.LeaseToken
	firstResponse := f.request(t, "POST", matchPath+"/result", captureWorkflowBody(t, match))
	firstBody := firstResponse.Body.String()
	matched := captureWorkflowJSON[templateMatchResultResponse](t, firstResponse, http.StatusOK)
	if matched.Run.Decision != "matched" || matched.Run.SelectedTemplateID != f.template || len(matched.RegistrationRuns) != 1 {
		t.Fatalf("matching did not schedule registration: %+v", matched)
	}
	run := matched.RegistrationRuns[0]
	match.DurationMS++
	replayed := f.request(t, "POST", matchPath+"/result", captureWorkflowBody(t, match))
	if replayed.Code != http.StatusOK || replayed.Body.String() != firstBody {
		t.Fatalf("matching replay changed its receipt: status=%d body=%s", replayed.Code, replayed.Body.String())
	}

	registrationTask := f.claim(t, run.RuntimeTaskID)
	registered, crop := uuid.NewString(), uuid.NewString()
	pageHash, cropHash := strings.Repeat("c", 64), strings.Repeat("d", 64)
	f.asset(t, registered, "registered_page", run.ID, pageHash)
	f.asset(t, crop, "answer_segment_crop", run.ID, cropHash)
	result := RegistrationResultInput{
		TaskID: registrationTask.ID, LeaseToken: registrationTask.LeaseToken, ResultVersion: "fixture-v1", DurationMS: 31,
		RegisteredFileAssetID: registered, RegisteredSHA256: pageHash, Confidence: .74, Method: "fixture",
		SourceToTemplate: []any{}, TemplateToSource: []any{}, GuardReport: map[string]any{"alignment": "review"},
		Segments: []SegmentCropInput{{
			QuestionID: f.question, FileAssetID: crop, SHA256: cropHash,
			NormalizedBBox: map[string]any{"x": .1, "y": .2, "width": .3, "height": .4},
			PixelBBox:      map[string]any{"x": 42, "y": 120, "width": 126, "height": 240},
		}},
	}
	registrationPath := "/api/v1/internal/page-registration-runs/" + run.ID + "/result"
	completed := captureWorkflowJSON[struct{ Run RegistrationRun }](t, f.request(t, "POST", registrationPath, captureWorkflowBody(t, result)), http.StatusOK).Run
	if completed.ProcessingStatus != "completed" || completed.MatchStatus != "needs_review" || completed.RegisteredFileAssetID != registered {
		t.Fatalf("low confidence bypassed manual review: %+v", completed)
	}
	confirmPath := "/api/v1/page-registration-runs/" + run.ID + "/confirm"
	requireCaptureWorkflowError(t, f.request(t, "POST", confirmPath, `{"reason":"  "}`), http.StatusBadRequest, "capture_invalid_input")
	confirmed := captureWorkflowJSON[struct{ Run RegistrationRun }](t, f.request(t, "POST", confirmPath, `{"reason":"checked crop and page"}`), http.StatusOK).Run
	if confirmed.MatchStatus != "matched" {
		t.Fatalf("review did not confirm registration: %+v", confirmed)
	}
	matchReplay := f.request(t, "POST", matchPath+"/result", captureWorkflowBody(t, match))
	if matchReplay.Code != http.StatusOK || matchReplay.Body.String() != firstBody {
		t.Fatalf("later registration state changed the match receipt: status=%d body=%s", matchReplay.Code, matchReplay.Body.String())
	}
	// 已确认的运行允许同一回执重放，耗时可以变化。修改切片坐标则与已接受的产物冲突。
	result.DurationMS++
	reviewed := captureWorkflowJSON[struct{ Run RegistrationRun }](t, f.request(t, "POST", registrationPath, captureWorkflowBody(t, result)), http.StatusOK).Run
	if reviewed.MatchStatus != "matched" || reviewed.RegisteredFileAssetID != registered {
		t.Fatalf("replay reverted the review decision: %+v", reviewed)
	}
	result.Segments[0].PixelBBox["x"] = 43
	requireCaptureWorkflowError(t, f.request(t, "POST", registrationPath, captureWorkflowBody(t, result)), http.StatusConflict, "capture_worker_result_conflict")
	var cropID, cropX, segmentStatus, batchStatus string
	var readyCount int
	if err := f.db.QueryRowContext(f.ctx, `SELECT p.status,p.revision,b.status,b.normal_count,s.crop_file_asset_id::text,s.pixel_bbox->>'x',s.status
FROM capture_page p JOIN capture_batch b ON b.tenant_id=p.tenant_id AND b.id=p.capture_batch_id
JOIN answer_segment s ON s.tenant_id=p.tenant_id AND s.submission_page_id=p.submission_page_id
WHERE p.tenant_id=$1 AND p.id=$2`, f.tenant, f.page).Scan(&pageStatus, &pageRevision, &batchStatus, &readyCount, &cropID, &cropX, &segmentStatus); err != nil || pageStatus != "ready" || pageRevision != 6 || batchStatus != "ready" || readyCount != 1 || cropID != crop || cropX != "42" || segmentStatus != "needs_manual_review" {
		t.Fatalf("review or replay changed page/crop projections: page=%s/%d batch=%s/%d crop=%s/%s/%s err=%v", pageStatus, pageRevision, batchStatus, readyCount, cropID, cropX, segmentStatus, err)
	}
}

func TestCapturePostgresTemplateFailureKeepsNewerPageReview(t *testing.T) {
	f := newCaptureRegistrationFixture(t)
	path, task := f.queueTemplateMatch(t)
	type response struct {
		Run        TemplateMatchRun
		TaskStatus string `json:"task_status"`
	}
	failure := TemplateMatchFailureInput{TaskID: task.ID, LeaseToken: task.LeaseToken, Retryable: true, ErrorCode: "synthetic_template_read_error"}
	first := captureWorkflowJSON[response](t, f.request(t, "POST", path+"/fail", captureWorkflowBody(t, failure)), http.StatusOK)
	if first.Run.ProcessingStatus != "retryable_error" || first.TaskStatus != workerruntime.StatusQueued {
		t.Fatalf("retryable failure left no retry: %+v", first)
	}
	var pageStatus, batchStatus string
	var revision, reviewCount int
	if err := f.db.QueryRowContext(f.ctx, `SELECT status,revision FROM capture_page WHERE tenant_id=$1 AND id=$2`, f.tenant, f.page).Scan(&pageStatus, &revision); err != nil || pageStatus != "page_matching" || revision != 3 {
		t.Fatalf("retryable failure changed page review state: page=%s/%d err=%v", pageStatus, revision, err)
	}
	// 质检可以在模板匹配重试期间拒绝当前页面。旧匹配仍可记录失败，但不能更改新页面或重复计入批次。
	f.exec(t, `UPDATE agent_worker_task SET not_before=now()-interval '1 second' WHERE tenant_id=$1 AND id=$2`, f.tenant, task.ID)
	retry := f.claim(t, task.ID)
	f.exec(t, `UPDATE submission_page SET quality_status='failed' WHERE tenant_id=$1 AND id=$2`, f.tenant, f.submissionPage)
	f.exec(t, `UPDATE capture_page SET status='quality_rejected',revision=revision+1 WHERE tenant_id=$1 AND id=$2`, f.tenant, f.page)
	requireCaptureWorkflowError(t, f.request(t, "POST", path+"/fail", captureWorkflowBody(t, failure)), http.StatusConflict, "capture_worker_lease_invalid")
	failure.LeaseToken, failure.Retryable = retry.LeaseToken, false
	terminal := captureWorkflowJSON[response](t, f.request(t, "POST", path+"/fail", captureWorkflowBody(t, failure)), http.StatusOK)
	if terminal.Run.ProcessingStatus != "terminal_error" || terminal.TaskStatus != workerruntime.StatusFailed {
		t.Fatalf("terminal failure not recorded: %+v", terminal)
	}
	if err := f.db.QueryRowContext(f.ctx, `SELECT p.status,p.revision,b.status,b.review_count
FROM capture_page p JOIN capture_batch b ON b.tenant_id=p.tenant_id AND b.id=p.capture_batch_id
WHERE p.tenant_id=$1 AND p.id=$2`, f.tenant, f.page).Scan(&pageStatus, &revision, &batchStatus, &reviewCount); err != nil || pageStatus != "quality_rejected" || revision != 4 || batchStatus != "needs_review" || reviewCount != 1 {
		t.Fatalf("template failure overwrote newer quality review: page=%s/%d batch=%s/%d err=%v", pageStatus, revision, batchStatus, reviewCount, err)
	}
}

func TestCapturePostgresCorrectionPreviewRequiresCurrentDraftAndPreservesReceipt(t *testing.T) {
	f := newCaptureRegistrationFixture(t)
	base := uuid.NewString()
	f.exec(t, `INSERT INTO page_registration_run(id,tenant_id,capture_page_id,submission_page_id,source_file_asset_id,source_sha256,template_id,template_content_hash,page_no,profile_version,processing_status,match_status)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,1,'fixture','completed','needs_review')`, base, f.tenant, f.page, f.submissionPage, f.source, f.sourceHash, f.template, f.templateHash)
	basePath := "/api/v1/page-registration-runs/" + base
	editorContext := captureWorkflowJSON[struct{ Context RegistrationCorrectionContext }](t, f.request(t, "GET", basePath+"/correction-context", ""), http.StatusOK).Context
	if editorContext.RegistrationRunID != base || editorContext.ExamID != f.exam || editorContext.SourceFileAssetID != f.source || editorContext.PageRevision != 3 || editorContext.TemplateWidth != 420 || editorContext.TemplateHeight != 600 {
		t.Fatalf("correction editor received the wrong source or geometry: %+v", editorContext)
	}
	anchors := []NormalizedPoint{{.1, .1}, {.9, .1}, {.9, .9}, {.1, .9}}
	fullPage := []NormalizedPoint{{0, 0}, {1, 0}, {1, 1}, {0, 1}}
	input := CreateRegistrationCorrectionInput{PageRevision: 2, SourcePoints: anchors, TemplatePoints: anchors}
	requireCaptureWorkflowError(t, f.request(t, "POST", basePath+"/corrections", captureWorkflowBody(t, input)), http.StatusConflict, "capture_revision_conflict")
	input.PageRevision = 3
	type response struct {
		Correction RegistrationCorrection
		TaskStatus string `json:"task_status"`
	}
	draft := captureWorkflowJSON[response](t, f.request(t, "POST", basePath+"/corrections", captureWorkflowBody(t, input)), http.StatusCreated).Correction
	if draft.Status != "draft" || !slices.Equal(draft.TemplatePoints, fullPage) {
		t.Fatalf("ordinary correction must use full template corners: %+v", draft)
	}
	input.AdvancedAnchorMode = true
	advanced := captureWorkflowJSON[response](t, f.request(t, "POST", basePath+"/corrections", captureWorkflowBody(t, input)), http.StatusCreated).Correction
	if advanced.ID == draft.ID || !slices.Equal(advanced.TemplatePoints, anchors) {
		t.Fatalf("advanced draft did not preserve reviewed anchors: %+v", advanced)
	}
	draftPath := "/api/v1/page-registration-corrections/" + draft.ID
	superseded := captureWorkflowJSON[response](t, f.request(t, "GET", draftPath, ""), http.StatusOK).Correction
	if superseded.Status != "superseded" {
		t.Fatalf("previous draft can still be modified: %+v", superseded)
	}
	requireCaptureWorkflowError(t, f.request(t, "POST", draftPath+"/preview", `{"revision":1}`), http.StatusConflict, "capture_invalid_transition")

	path := "/api/v1/page-registration-corrections/" + advanced.ID
	callback := "/api/v1/internal/page-registration-corrections/" + advanced.ID
	queued := captureWorkflowJSON[response](t, f.request(t, "POST", path+"/preview", `{"revision":1}`), http.StatusAccepted).Correction
	first := f.claim(t, queued.RuntimeTaskID)
	requireCaptureWorkflowError(t, f.request(t, "POST", path+"/preview", `{"revision":1}`), http.StatusConflict, "capture_revision_conflict")
	failure := CorrectionPreviewFailureInput{TaskID: first.ID, LeaseToken: first.LeaseToken, ErrorCode: "synthetic_preview_failed"}
	failed := captureWorkflowJSON[response](t, f.request(t, "POST", callback+"/failure", captureWorkflowBody(t, failure)), http.StatusOK)
	if failed.Correction.Status != "failed" || failed.Correction.Revision != 3 || failed.TaskStatus != workerruntime.StatusFailed {
		t.Fatalf("preview failure did not allow another attempt: %+v", failed)
	}
	queued = captureWorkflowJSON[response](t, f.request(t, "POST", path+"/preview", `{"revision":3}`), http.StatusAccepted).Correction
	second := f.claim(t, queued.RuntimeTaskID)
	if queued.AttemptCount != 2 || queued.Revision != 4 || second.ID == first.ID || second.IdempotencyKey == first.IdempotencyKey {
		t.Fatalf("retry reused an obsolete preview task: %+v task=%s", queued, second.ID)
	}
	requireCaptureWorkflowError(t, f.request(t, "POST", callback+"/failure", captureWorkflowBody(t, failure)), http.StatusConflict, "correction_task_mismatch")
	preview, crop := uuid.NewString(), uuid.NewString()
	previewHash, cropHash := strings.Repeat("e", 64), strings.Repeat("f", 64)
	f.asset(t, preview, "page_registration_correction_preview", advanced.ID, previewHash)
	f.asset(t, crop, "page_registration_correction_preview", advanced.ID, cropHash)
	result := CorrectionPreviewResultInput{
		TaskID: first.ID, LeaseToken: first.LeaseToken, ResultVersion: "fixture-v1", DurationMS: 20,
		PreviewRegisteredFileAssetID: preview, PreviewRegisteredSHA256: previewHash, Coverage: .91,
		SourceToTemplate: []any{[]float64{1, 0, 0}, []float64{0, 1, 0}, []float64{0, 0, 1}},
		TemplateToSource: []any{[]float64{1, 0, 0}, []float64{0, 1, 0}, []float64{0, 0, 1}},
		ValidationReport: map[string]any{"passed": true},
		Segments:         []SegmentCropInput{{QuestionID: f.question, FileAssetID: crop, SHA256: cropHash}},
	}
	requireCaptureWorkflowError(t, f.request(t, "POST", callback+"/result", captureWorkflowBody(t, result)), http.StatusConflict, "correction_task_mismatch")
	result.TaskID, result.LeaseToken = second.ID, second.LeaseToken

	// 临时故障由同一个任务的新租约恢复。领域投影写入失败时，原租约、预览修订和审计都必须保留原样。
	failure = CorrectionPreviewFailureInput{
		TaskID: second.ID, LeaseToken: second.LeaseToken, Retryable: true, ErrorCode: "synthetic_preview_timeout",
		ErrorDetail: map[string]any{"step": "download"}, DurationMS: 12,
	}
	f.exec(t, `CREATE FUNCTION reject_correction_failure() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF EXISTS (SELECT 1 FROM agent_worker_task WHERE id=NEW.runtime_task_id AND status='queued') THEN
    RAISE EXCEPTION 'synthetic correction failure projection';
  END IF;
  RETURN NEW;
END $$`)
	f.exec(t, `CREATE TRIGGER reject_correction_failure BEFORE UPDATE ON page_registration_correction
FOR EACH ROW EXECUTE FUNCTION reject_correction_failure()`)
	auditCount := len(f.audit.events)
	requireCaptureWorkflowError(t, f.request(t, "POST", callback+"/failure", captureWorkflowBody(t, failure)), http.StatusInternalServerError, "capture_operation_failed")
	afterRollback := captureWorkflowJSON[response](t, f.request(t, "GET", path, ""), http.StatusOK).Correction
	leased, err := f.runtime.Get(f.ctx, f.tenant, second.ID)
	if err != nil || leased.Status != workerruntime.StatusLeased || leased.LeaseToken != second.LeaseToken || leased.Revision != second.Revision || afterRollback.Revision != 4 || len(f.audit.events) != auditCount {
		t.Fatalf("failed update consumed lease or changed correction/audit: task=%+v correction=%+v audits=%d err=%v", leased, afterRollback, len(f.audit.events), err)
	}
	f.exec(t, `DROP TRIGGER reject_correction_failure ON page_registration_correction`)
	retry := captureWorkflowJSON[response](t, f.request(t, "POST", callback+"/failure", captureWorkflowBody(t, failure)), http.StatusOK)
	if retry.TaskStatus != workerruntime.StatusQueued || retry.Correction.Status != "queued" || retry.Correction.RuntimeTaskID != second.ID || retry.Correction.Revision != 5 || retry.Correction.AttemptCount != 2 || retry.Correction.ErrorCode != failure.ErrorCode {
		t.Fatalf("retryable failure discarded current preview: %+v", retry)
	}
	requireCaptureWorkflowError(t, f.request(t, "POST", path+"/preview", `{"revision":5}`), http.StatusConflict, "capture_invalid_transition")
	f.exec(t, `UPDATE agent_worker_task SET not_before=now()-interval '1 second' WHERE tenant_id=$1 AND id=$2`, f.tenant, second.ID)
	reclaimed := f.claim(t, second.ID)
	if reclaimed.LeaseToken == second.LeaseToken || reclaimed.AttemptCount != 2 {
		t.Fatalf("retry did not create a new lease on the same task: %+v", reclaimed)
	}
	requireCaptureWorkflowError(t, f.request(t, "POST", callback+"/failure", captureWorkflowBody(t, failure)), http.StatusConflict, "capture_worker_lease_invalid")
	requireCaptureWorkflowError(t, f.request(t, "POST", callback+"/result", captureWorkflowBody(t, result)), http.StatusConflict, "capture_worker_lease_invalid")
	result.LeaseToken = reclaimed.LeaseToken
	if len(f.audit.events) != auditCount+1 {
		t.Fatalf("only committed retryable failure should add an audit: %+v", f.audit.events)
	}
	var failureReasons []string
	for _, event := range f.audit.events {
		if event.Action == "page.registration_correction_failed" {
			if event.TenantID != f.tenant || event.ActorID != f.actor || event.TargetType != "page_registration_correction" || event.TargetID != advanced.ID {
				t.Fatalf("correction failure audit has wrong scope: %+v", event)
			}
			failureReasons = append(failureReasons, event.Reason)
		}
	}
	if !slices.Equal(failureReasons, []string{"synthetic_preview_failed", "synthetic_preview_timeout"}) {
		t.Fatalf("unexpected audits for terminal and retryable failures: %v", failureReasons)
	}

	result.Coverage = .69
	requireCaptureWorkflowError(t, f.request(t, "POST", callback+"/result", captureWorkflowBody(t, result)), http.StatusBadRequest, "capture_invalid_input")
	result.Coverage = .91
	ready := captureWorkflowJSON[response](t, f.request(t, "POST", callback+"/result", captureWorkflowBody(t, result)), http.StatusOK).Correction
	if ready.Status != "preview_ready" || ready.Revision != 6 || ready.ErrorCode != "" || ready.PreviewRegisteredFileAssetID != preview || len(ready.PreviewSegments) != 1 || ready.PreviewSegments[0].FileAssetID != crop {
		t.Fatalf("valid retry did not preserve preview evidence: %+v", ready)
	}
	result.DurationMS++
	replayed := captureWorkflowJSON[response](t, f.request(t, "POST", callback+"/result", captureWorkflowBody(t, result)), http.StatusOK).Correction
	if replayed.Revision != ready.Revision || replayed.PreviewRegisteredFileAssetID != preview {
		t.Fatalf("replay changed completed preview: %+v", replayed)
	}
	result.ValidationReport["passed"] = false
	requireCaptureWorkflowError(t, f.request(t, "POST", callback+"/result", captureWorkflowBody(t, result)), http.StatusConflict, "capture_worker_result_conflict")
	saved := captureWorkflowJSON[response](t, f.request(t, "GET", path, ""), http.StatusOK).Correction
	task, err := f.runtime.Get(f.ctx, f.tenant, second.ID)
	if saved.ValidationReport["passed"] != true || task.Status != workerruntime.StatusSucceeded || task.DurationMS != 20 || err != nil {
		t.Fatalf("conflicting replay modified preview or task receipt: preview=%+v task=%+v err=%v", saved, task, err)
	}
	// 预览成功只保存待审核的产物，必须等人工应用才可替换活动配准、切片和批次状态。
	var pageStatus, batchStatus, baseStatus string
	var pageRevision, batchRevision, segments int
	if err := f.db.QueryRowContext(f.ctx, `SELECT p.status,p.revision,b.status,b.revision,r.processing_status,
 (SELECT count(*) FROM answer_segment WHERE tenant_id=$1 AND submission_page_id=p.submission_page_id)
FROM capture_page p JOIN capture_batch b ON b.tenant_id=p.tenant_id AND b.id=p.capture_batch_id
JOIN page_registration_run r ON r.tenant_id=p.tenant_id AND r.capture_page_id=p.id
WHERE p.tenant_id=$1 AND p.id=$2 AND r.id=$3`, f.tenant, f.page, base).Scan(&pageStatus, &pageRevision, &batchStatus, &batchRevision, &baseStatus, &segments); err != nil || pageStatus != "normalized" || pageRevision != 3 || batchStatus != "processing" || batchRevision != 1 || baseStatus != "completed" || segments != 0 {
		t.Fatalf("preview changed active evidence: page=%s/%d batch=%s/%d run=%s segments=%d err=%v", pageStatus, pageRevision, batchStatus, batchRevision, baseStatus, segments, err)
	}
}

func TestCaptureCorrectionFailureRejectsUnencodableDetailsBeforePersistence(t *testing.T) {
	_, _, err := new(PostgresStore).SubmitRegistrationCorrectionFailureCommand(t.Context(), "tenant", "correction", CorrectionPreviewFailureInput{
		ErrorCode: "synthetic", ErrorDetail: map[string]any{"unsupported": make(chan int)},
	})
	var unsupported *json.UnsupportedTypeError
	if !errors.As(err, &unsupported) {
		t.Fatalf("expected an unsupported failure detail error, got %v", err)
	}
}

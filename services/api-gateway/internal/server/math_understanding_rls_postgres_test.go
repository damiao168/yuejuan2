package server

import (
	"database/sql"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/mathunderstanding"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

func TestMathUnderstandingTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin", "grader"})
	tenantID, contract := seedMathUnderstandingRLSCrop(t, admin)
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRLSRouter(runtime, maintenanceRLSFixturePool(t, admin, dsn))
	manager := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	grader := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	worker := loginMathUnderstandingRLSWorker(t, admin, router)

	recognition := claimMathUnderstandingRLSTasks(t, router, worker, "math-understanding", 1)
	if len(recognition) != 1 || recognition[0]["source_id"] != contract.AnswerSegmentID || recognition[0]["tenant_id"] != tenantID {
		t.Fatalf("platform worker did not claim seeded school recognition: %#v", recognition)
	}
	recognitionPath, recognitionHeaders := mathUnderstandingRLSRequest(t, "math-understanding", recognition[0])
	workerInput := e2ePostJSON(t, router, http.MethodGet, recognitionPath+"/input", worker, "", http.StatusOK, recognitionHeaders)["task"].(map[string]any)
	if workerInput["exam_question_snapshot_id"] != contract.ExamQuestionSnapshotID || workerInput["input_hash"] != contract.InputHash {
		t.Fatalf("worker recognition input lost its frozen scope: %#v", workerInput)
	}
	result := e2ePostJSON(t, router, http.MethodPost, recognitionPath+"/complete", worker, story056JSON(t, map[string]any{
		"lease_token": recognition[0]["lease_token"], "duration_ms": 1, "artifact": contract,
	}), http.StatusOK, recognitionHeaders)
	parent := result["artifact"].(map[string]any)
	parentID := e2eString(t, parent, "id")
	if parent["tenant_id"] != tenantID || parent["stage"] != "recognition" || parent["version"] != float64(1) {
		t.Fatalf("recognition persisted in the wrong scope or version: %#v", parent)
	}

	evidencePath := "/api/v1/math-answer-segments/" + contract.AnswerSegmentID + "/understanding"
	correctionPath := "/api/v1/math-understanding/" + parentID + "/corrections"
	e2eExpectStatus(t, router, http.MethodGet, evidencePath, grader, "", http.StatusForbidden)
	contract.SolutionGraph.Steps[0].NormalizedText = "Synthetic teacher revision"
	revision := int64(0)
	correctionBody := story056JSON(t, mathunderstanding.CreateCorrectionInput{
		ExpectedArtifactVersion: 1, ExpectedCorrectionRevision: &revision, CorrectedContract: contract,
		Operations: []mathunderstanding.CorrectionOperation{{Type: "correct_formula", TargetID: "f1"}},
	})
	e2eExpectStatus(t, router, http.MethodPost, correctionPath, grader, correctionBody, http.StatusForbidden)
	corrected := e2ePostJSON(t, router, http.MethodPost, correctionPath, manager, correctionBody, http.StatusCreated)
	correction := corrected["correction"].(map[string]any)
	correctionID := e2eString(t, correction, "id")
	verificationID := e2eString(t, corrected, "verification_task_id")
	if corrected["verification_status"] != "queued" || correction["revision"] != float64(1) {
		t.Fatalf("correction did not append a scoped verification revision: %#v", corrected)
	}
	e2eExpectStatus(t, router, http.MethodPost, correctionPath, manager, correctionBody, http.StatusConflict)
	read := e2eGetJSON(t, router, evidencePath, manager, http.StatusOK)
	if read["corrected"] != true || read["correction_revision"] != float64(1) ||
		read["artifact"].(map[string]any)["id"] != parentID {
		t.Fatalf("review route lost corrected evidence: %#v", read)
	}
	assertMathUnderstandingRLSVerification(t, router, worker, parentID, verificationID, e2eString(t, result, "verification_task_id"))
	verified := e2eGetJSON(t, router, evidencePath, manager, http.StatusOK)["artifact"].(map[string]any)
	if verified["stage"] != "verified" || verified["parent_artifact_id"] != parentID || verified["correction_revision"] != float64(1) {
		t.Fatalf("review route did not see current verified revision: %#v", verified)
	}

	// 同一连接经管理员和跨租户 Worker 使用后，空作用域和平台默认租户均不能直接读取学校证据。
	for _, scope := range []string{"", auth.PlatformTenantID, tenantID, ""} {
		var artifacts, corrections int
		err := runtime.QueryRowContext(db.WithTenant(t.Context(), scope), `
SELECT (SELECT count(*) FROM math_understanding_artifact WHERE answer_segment_id=$1),
       (SELECT count(*) FROM math_understanding_correction WHERE id=$2)`, contract.AnswerSegmentID, correctionID).Scan(&artifacts, &corrections)
		if err != nil || scope == tenantID && (artifacts != 2 || corrections != 1) || scope != tenantID && (artifacts != 0 || corrections != 0) {
			t.Fatalf("unexpected math evidence for scope %q: artifacts=%d corrections=%d err=%v", scope, artifacts, corrections, err)
		}
	}
}

func assertMathUnderstandingRLSVerification(t *testing.T, router http.Handler, token, parentID, verificationID, originalVerificationID string) {
	t.Helper()
	// 识别和教师修订分别排队。按持久任务 ID 选择修订关联的租约，避免错误验证旧识别结果。
	claimed := claimMathUnderstandingRLSTasks(t, router, token, "math-verification", 2)
	var correctedTask, originalTask map[string]any
	for _, task := range claimed {
		switch task["id"] {
		case verificationID:
			correctedTask = task
		case originalVerificationID:
			originalTask = task
		}
	}
	if len(claimed) != 2 || correctedTask == nil || originalTask == nil {
		t.Fatalf("claim did not return both verification revisions: %#v", claimed)
	}
	path, headers := mathUnderstandingRLSRequest(t, "math-verification", correctedTask)
	_, originalHeaders := mathUnderstandingRLSRequest(t, "math-verification", originalTask)
	e2eExpectStatus(t, router, http.MethodGet, path+"/input", token, "", http.StatusForbidden, originalHeaders)
	input := e2ePostJSON(t, router, http.MethodGet, path+"/input", token, "", http.StatusOK, headers)
	if input["task"].(map[string]any)["correction_revision"] != float64(1) {
		t.Fatalf("worker lost fixed correction revision: %#v", input)
	}
	steps := input["contract"].(map[string]any)["solution_graph"].(map[string]any)["steps"].([]any)
	if steps[0].(map[string]any)["normalized_text"] != "Synthetic teacher revision" {
		t.Fatalf("verification input did not include the original correction: %#v", input)
	}
	callback := story056JSON(t, map[string]any{
		"lease_token": correctedTask["lease_token"], "duration_ms": 1, "artifact_id": parentID,
		"artifact_version": 1, "correction_revision": 1,
		"verifications": []mathunderstanding.MathVerification{{ID: "solve-f1", FormulaID: "f1", StepID: "s1", Kind: "constraint",
			Status: "verified", ReasonCode: "solution_set_computed", Domain: "real", Engine: "sympy", EngineVersion: "1.14.0", RulesetVersion: "v1", Confidence: 1}},
	})
	first := e2eExpectStatus(t, router, http.MethodPost, path+"/complete", token, callback, http.StatusOK, headers)
	replay := e2eExpectStatus(t, router, http.MethodPost, path+"/complete", token, callback, http.StatusOK, headers)
	if replay.Body.String() != first.Body.String() {
		t.Fatalf("completed verification returned a different receipt: %s / %s", first.Body.String(), replay.Body.String())
	}
	e2eExpectStatus(t, router, http.MethodGet, path+"/input", token, "", http.StatusForbidden, headers)
}

func claimMathUnderstandingRLSTasks(t *testing.T, router http.Handler, token, queue string, limit int) []map[string]any {
	t.Helper()
	body := story056JSON(t, workerruntime.ClaimInput{
		QueueName: queue, WorkerService: "ocr-worker", WorkerInstanceID: "synthetic-math-rls-worker", Limit: limit, LeaseSeconds: 300,
	})
	raw := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/worker/tasks/claim", token, body, http.StatusOK)["tasks"].([]any)
	tasks := make([]map[string]any, 0, len(raw))
	for _, task := range raw {
		tasks = append(tasks, task.(map[string]any))
	}
	return tasks
}

func mathUnderstandingRLSRequest(t *testing.T, queue string, task map[string]any) (string, map[string]string) {
	t.Helper()
	id := e2eString(t, task, "id")
	return "/api/v1/internal/" + queue + "/tasks/" + id, map[string]string{
		workerruntime.TaskIDHeader: id, workerruntime.TaskLeaseHeader: e2eString(t, task, "lease_token"),
		workerruntime.WorkerServiceHeader: e2eString(t, task, "worker_service"), workerruntime.WorkerInstanceIDHeader: e2eString(t, task, "worker_instance_id"),
	}
}

func loginMathUnderstandingRLSWorker(t *testing.T, admin *sql.DB, router http.Handler) string {
	t.Helper()
	const username = "math_rls_ocr_worker"
	hash, err := auth.HashPassword(e2ePassword)
	if err != nil {
		t.Fatal(err)
	}
	var userID string
	if err := admin.QueryRowContext(t.Context(), `INSERT INTO app_user(tenant_id,username,display_name,password_hash,status)
VALUES($1,$2,'Synthetic math RLS worker',$3,'active') RETURNING id::text`, auth.PlatformTenantID, username, hash).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(t.Context(), `INSERT INTO user_role(tenant_id,user_id,role_id,data_scope)
SELECT tenant_id,$2,id,'{"scope":"service"}' FROM role WHERE tenant_id=$1 AND code=$3`, auth.PlatformTenantID, userID, auth.RoleOCRWorker); err != nil {
		t.Fatal(err)
	}
	login := story056JSON(t, map[string]string{"tenant_code": "platform", "username": username, "password": e2ePassword, "client_type": "service"})
	return e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", login, http.StatusOK), "access_token")
}

func seedMathUnderstandingRLSCrop(t *testing.T, admin *sql.DB) (string, mathunderstanding.CreateArtifactInput) {
	t.Helper()
	var tenantID string
	if err := admin.QueryRowContext(t.Context(), `SELECT id::text FROM tenant WHERE code='demo'`).Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	actorID := e2eLookupUserID(t, admin, "demo", "tenant_admin")
	schoolID, examID, questionID, profileID, snapshotID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	submissionID, pageID, cropID, segmentID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	cropHash := strings.Repeat("b", 64)
	// 提交有效裁图后，现有题块触发器用冻结快照排出识别任务。后续认领和回调均走网关路由。
	for _, seed := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO school(id,tenant_id,name,code,status) VALUES($2,$1,'Synthetic math school','math-rls','active')`, []any{tenantID, schoolID}},
		{`INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES($2,$1,$3,'Synthetic math exam','mathematics','quiz',10,'grading','human_review_required','manual_after_confirmation',$4)`, []any{tenantID, examID, schoolID, actorID}},
		{`INSERT INTO question(id,tenant_id,exam_id,question_no,question_type,score,sort_order,status)
VALUES($2,$1,$3,'Q1','short_answer',10,1,'active')`, []any{tenantID, questionID, examID}},
		{`INSERT INTO subject_profile(id,tenant_id,code,education_stage,subject_code,version)
VALUES($2,$1,'synthetic-math-rls','junior','mathematics',1)`, []any{tenantID, profileID}},
		{`INSERT INTO exam_question_snapshot(id,tenant_id,exam_id,question_id,subject_profile_id,subject_profile_version,archetype_code,
allowed_evidence_types,risk_tier,profile_snapshot_json,archetype_snapshot_json,rubric_snapshot_json,scoring_policy_snapshot_json,content_hash)
VALUES($2,$1,$3,$4,$5,1,'structured_steps','["math_step"]','R1','{"subject_code":"mathematics"}','{"code":"structured_steps"}',
'{}','{"mode":"AI_ASSIST"}',repeat('c',64))`, []any{tenantID, snapshotID, examID, questionID, profileID}},
		{`INSERT INTO submission(id,tenant_id,exam_id,source_type,status,collected_by) VALUES($2,$1,$3,'manual_import','created',$4)`, []any{tenantID, submissionID, examID, actorID}},
		{`INSERT INTO file_asset(id,tenant_id,school_id,exam_id,submission_id,owner_type,owner_id,original_name,content_type,size_bytes,
hash_sha256,storage_bucket,storage_key,visibility,uploaded_by)
VALUES($2,$1,$3,$4,$5,'answer_segment_crop',$6,'crop.png','image/png',1,$7,'math-rls-fixture','crop.png','private',$8)`,
			[]any{tenantID, cropID, schoolID, examID, submissionID, segmentID, cropHash, actorID}},
		{`INSERT INTO submission_page(id,tenant_id,submission_id,file_asset_id,page_no,status) VALUES($2,$1,$3,$4,1,'accepted')`, []any{tenantID, pageID, submissionID, cropID}},
		{`INSERT INTO answer_segment(id,tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status,
crop_file_asset_id,crop_sha256,processing_status)
VALUES($2,$1,$3,$4,$5,'Q1','{"x":0.1,"y":0.1,"w":0.5,"h":0.5}','manual','accepted',$6,$7,'completed')`,
			[]any{tenantID, segmentID, submissionID, pageID, questionID, cropID, cropHash}},
	} {
		if _, err := admin.ExecContext(t.Context(), seed.query, seed.args...); err != nil {
			t.Fatalf("seed school math crop: %v", err)
		}
	}
	box := mathunderstanding.BoundingBox{X: .1, Y: .1, Width: .5, Height: .2}
	return tenantID, mathunderstanding.CreateArtifactInput{
		SubjectCode: "mathematics", AnswerSegmentID: segmentID, ExamQuestionSnapshotID: snapshotID, InputHash: cropHash, EngineVersion: "fixture-v1",
		Blocks: []mathunderstanding.MathAnswerBlock{{ID: "b1", Kind: "formula", Status: "active", BoundingBox: box,
			RecognitionEngine: "fixture", RecognitionVersion: "v1", RecognitionConfidence: .9, StructureConfidence: .9, SourceImageHash: cropHash}},
		Formulas: []mathunderstanding.FormulaArtifact{{ID: "f1", BlockID: "b1", BoundingBox: box, CanonicalLatex: "x=2",
			RecognitionEngine: "fixture", RecognitionVersion: "v1", ParserVersion: "v1", ParseStatus: "parsed", Confidence: .9}},
		SolutionGraph: mathunderstanding.SolutionGraph{ID: "g1", AnswerSegmentID: segmentID, BuilderVersion: "fixture", FormulaModelVersion: "v1", OverallConfidence: .9,
			Steps: []mathunderstanding.SolutionStep{{ID: "s1", OrderHint: 1, BlockIDs: []string{"b1"}, FormulaIDs: []string{"f1"}, Confidence: .9}}},
		Relations: []mathunderstanding.SpatialRelation{}, Verifications: []mathunderstanding.MathVerification{}, RubricEvidence: []mathunderstanding.RubricEvidence{},
	}
}

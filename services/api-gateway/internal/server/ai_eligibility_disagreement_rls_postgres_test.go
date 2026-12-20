package server

import (
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/aieligibility"
	"edugrade-enterprise/services/api-gateway/internal/assessment"
	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/grading"
	"edugrade-enterprise/services/api-gateway/internal/subjective"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

func TestAIEligibilityDisagreementTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin", "grader"})
	e2eActivatePostgresUsers(t, admin, "platform", []string{"platform_admin"})
	f := seedBookmarkPostgresFixture(t, admin)
	snapshotID, routeTaskID, candidateID := seedAIHumanDisagreementSource(t, admin, f)
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	manager := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	grader := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	platform := e2eLoginWithTenant(t, router, "platform", "platform_admin", "ChangeMe123!")
	ctx := t.Context()

	const policy = "/api/v1/ai-eligibility/policy"
	const axis = "?subject_code=physics&education_stage=senior&archetype_code=exact_text&risk_tier=R2"
	const body = `{"subject_code":"physics","education_stage":"senior","archetype_code":"exact_text","risk_tier":"R2",` +
		`"min_ocr_quality":0.8,"min_parser_quality":0.8,"min_eval_n":10,"max_severe_error_rate":0.02,"allowed_modes":["HUMAN_PRIMARY"],"status":"active","expected_version":%d}`
	policyRow := e2ePostJSON(t, router, http.MethodPut, policy, manager, fmt.Sprintf(body, 0), http.StatusOK)["policy"].(map[string]any)
	policyID := e2eString(t, policyRow, "id")
	e2eExpectStatus(t, router, http.MethodGet, policy+axis, platform, "", http.StatusNotFound)
	e2eExpectStatus(t, router, http.MethodGet, policy+axis+"&tenant_id="+f.tenant, platform, "", http.StatusOK)
	e2eExpectStatus(t, router, http.MethodGet, policy+axis+"&tenant_id="+auth.PlatformTenantID, manager, "", http.StatusForbidden)

	// 以低权限运行连接记录准入，随后更新策略。对原运行重试必须取回冻结的旧版本。
	const decisions = "/api/v1/ai-eligibility/decisions"
	gate := aieligibility.NewService(aieligibility.NewPostgresStore(runtime))
	input := aieligibility.DecisionInput{
		RunItemID: "synthetic-ai-admission", RequestedMode: assessment.ScoringHumanPrimary,
		AssessmentSnapshot: assessment.ExamQuestionSnapshot{ID: snapshotID, SubjectCode: assessment.SubjectPhysics,
			EducationStage: assessment.StageSenior, ArchetypeCode: "exact_text", RiskTier: assessment.RiskR2},
	}
	tenantCtx := db.WithTenant(ctx, f.tenant)
	decision, err := gate.Decide(tenantCtx, f.tenant, input)
	if err != nil || decision.PolicyID != policyID || decision.PolicyVersion != 1 || decision.ExternalAIAllowed {
		t.Fatalf("persist tenant decision: %+v, %v", decision, err)
	}
	e2eExpectStatus(t, router, http.MethodPut, policy, manager, fmt.Sprintf(body, 1), http.StatusOK)
	replayed, err := gate.Decide(tenantCtx, f.tenant, input)
	if err != nil || replayed.ID != decision.ID || replayed.PolicyVersion != 1 {
		t.Fatalf("the original policy version did not survive replay: %+v, %v", replayed, err)
	}
	e2eExpectStatus(t, router, http.MethodGet, decisions+"/"+input.RunItemID, manager, "", http.StatusOK)
	e2eExpectStatus(t, router, http.MethodGet, decisions+"/"+input.RunItemID, platform, "", http.StatusNotFound)
	directory := e2eExpectStatus(t, router, http.MethodGet, decisions+"?q=物理", manager, "", http.StatusOK)
	if !strings.Contains(directory.Body.String(), decision.ID) {
		t.Fatalf("tenant decision not found in directory: %s", directory.Body.String())
	}
	assertQueuedAIAdmission(t, admin, runtime, dsn, f)

	// 正式人工提交从冻结答案和题目获得 AI 关联。分歧写入失败不会改变成绩提交状态，因此单独核实采集结果。
	submitted := e2ePostJSON(t, router, http.MethodPost, "/api/v1/review-tasks/"+f.task+"/submit", grader,
		`{"score":1,"expected_revision":1,"score_only":true,"rubric_selections":[]}`, http.StatusCreated)
	grade := submitted["human_grade"].(map[string]any)
	if grade["ai_grade_id"] != candidateID {
		t.Fatalf("review did not use the frozen AI suggestion: %+v", grade)
	}
	const disagreements = "/api/v1/ai-human-disagreements"
	listing := e2ePostJSON(t, router, http.MethodGet, disagreements, manager, "", http.StatusOK)["disagreements"].([]any)
	if len(listing) != 1 {
		t.Fatalf("want one disagreement after human submission: %+v", listing)
	}
	item := listing[0].(map[string]any)
	if item["human_grade_id"] != grade["id"] || item["ai_candidate_id"] != candidateID || item["status"] != "needs_review" {
		t.Fatalf("unexpected disagreement sources: %+v", item)
	}
	disagreementID := e2eString(t, item, "id")
	path := disagreements + "/" + disagreementID
	e2eExpectStatus(t, router, http.MethodGet, path, manager, "", http.StatusOK)
	e2eExpectStatus(t, router, http.MethodGet, path, platform, "", http.StatusNotFound)
	e2eExpectStatus(t, router, http.MethodPut, path+"/classification", manager, `{"taxonomy":"ocr_error","expected_revision":1}`, http.StatusOK)
	dataset := e2ePostJSON(t, router, http.MethodGet, disagreements+"/dataset", manager, "", http.StatusOK)["dataset"].([]any)
	if len(dataset) != 1 || dataset[0].(map[string]any)["taxonomy"] != "ocr_error" {
		t.Fatalf("classified disagreement missing from dataset: %+v", dataset)
	}
	routed := e2ePostJSON(t, router, http.MethodPost, path+"/route", manager,
		fmt.Sprintf(`{"review_task_id":%q,"expected_revision":2}`, routeTaskID), http.StatusOK)["disagreement"].(map[string]any)
	if routed["status"] != "routed" || routed["routed_review_task_id"] != routeTaskID || routed["revision"] != float64(3) {
		t.Fatalf("unexpected routed disagreement: %+v", routed)
	}
	// 审计触发器通过分歧来源解析学校，不能因启用行级安全丢失审计归属。
	const auditAction = "synthetic.disagreement_scope"
	if err := auth.NewPostgresStore(runtime).Audit(tenantCtx, auth.AuditEvent{TenantID: f.tenant, ActorID: f.grader,
		Action: auditAction, TargetType: "ai_human_disagreement", TargetID: disagreementID}); err != nil {
		t.Fatal(err)
	}
	var rightAuditScope bool
	if err := runtime.QueryRowContext(tenantCtx, `SELECT EXISTS (
  SELECT FROM audit_log a JOIN audit_log_scope scope ON scope.tenant_id=a.tenant_id AND scope.audit_id=a.id
  JOIN exam e ON e.tenant_id=scope.tenant_id AND e.id=scope.exam_id AND e.school_id=scope.school_id
  WHERE a.action=$1 AND a.target_id=$2 AND e.id=$3)`, auditAction, disagreementID, f.exam).Scan(&rightAuditScope); err != nil || !rightAuditScope {
		t.Fatalf("disagreement audit scope was not projected: %t, %v", rightAuditScope, err)
	}
	var visible int
	if err := runtime.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM ai_eligibility_policy)
+ (SELECT count(*) FROM ai_eligibility_decision) + (SELECT count(*) FROM ai_human_disagreement)`).Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("pooled connection leaked tenant rows: visible=%d err=%v", visible, err)
	}
}

func assertQueuedAIAdmission(t *testing.T, admin, runtime *sql.DB, dsn string, f bookmarkPostgresFixture) {
	t.Helper()
	// 领取使用维护连接。准入存储采用拒绝维护上下文的运行连接，以检验 Worker 确实切到了租约租户。
	workerDB := maintenanceRLSFixturePool(t, admin, dsn)
	ctx := t.Context()
	tenantCtx := db.WithTenant(ctx, f.tenant)
	gradingStore := subjective.NewPostgresStore(workerDB)
	value, err := gradingStore.LoadContext(tenantCtx, f.tenant, f.segment)
	if err != nil {
		t.Fatal(err)
	}
	run, err := gradingStore.GetOrCreateRun(tenantCtx, f.tenant, f.grader, subjective.CreateRunInput{
		AnswerSegmentID: f.segment, AnswerVersion: value.AnswerVersion, QuestionID: value.Question.ID,
		ExamQuestionSnapshotID: value.AssessmentSnapshot.ID, RubricVersion: value.Rubric.Version,
		ModelVersion: "synthetic-model", PromptVersion: "synthetic-prompt", MinConfidence: .8, RequestID: uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	workerStore := workerruntime.NewPostgresStore(workerDB)
	if _, err := workerStore.CreateTask(tenantCtx, f.tenant, f.grader, workerruntime.CreateTaskInput{
		TaskType: "ai_grade", QueueName: "subjective-grading", SourceType: "subjective_grading_run", SourceID: run.ID,
		PayloadSchemaVersion: "fixture-v1", IdempotencyKey: run.ID,
	}); err != nil {
		t.Fatal(err)
	}
	gate := aieligibility.NewService(aieligibility.NewPostgresStore(runtime))
	worker := subjective.NewHandler(gradingStore, subjective.NewMockLLMAdapter(), nil).
		WithWorkerRuntimeStore(workerStore).WithEligibilityGate(gate)
	queue, err := worker.NewWorkerQueue(10 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := queue.RunOnce(db.WithTenantMaintenance(ctx)); err != nil || !claimed {
		t.Fatalf("leased worker did not process the synthetic task: claimed=%t err=%v", claimed, err)
	}
	decision, err := gate.GetDecision(tenantCtx, f.tenant, run.ID)
	if err != nil || decision.PolicyVersion != 2 || decision.ExternalAIAllowed {
		t.Fatalf("lease-scoped decision missing or unexpected: %+v, %v", decision, err)
	}
}

func seedAIHumanDisagreementSource(t *testing.T, admin *sql.DB, f bookmarkPostgresFixture) (snapshotID, routeTaskID, candidateID string) {
	t.Helper()
	profileID, versionID := uuid.NewString(), uuid.NewString()
	snapshotID, routeTaskID, candidateID = uuid.NewString(), uuid.NewString(), uuid.NewString()
	bookmarkExec(t, admin, `INSERT INTO subject_profile (id,tenant_id,code,education_stage,subject_code,version)
VALUES ($1,$2,'ai-eligibility-rls-fixture','senior','physics',1)`, profileID, f.tenant)
	bookmarkExec(t, admin, `INSERT INTO exam_question_snapshot (id,tenant_id,exam_id,question_id,subject_profile_id,
  subject_profile_version,archetype_code,allowed_evidence_types,risk_tier,profile_snapshot_json,
  archetype_snapshot_json,rubric_snapshot_json,scoring_policy_snapshot_json,content_hash)
SELECT $1,tenant_id,exam_id,question_id,$3,1,'exact_text','[]','R2','{"education_stage":"senior","subject_code":"physics"}','{}',
  '{"version":"frozen-v1","max_score":5,"status":"approved","points":[{"id":"frozen-point","score":5}]}',
  '{"mode":"HUMAN_PRIMARY"}',$4 FROM review_task WHERE id=$2`, snapshotID, f.task, profileID, strings.Repeat("a", 64))
	bookmarkExec(t, admin, `INSERT INTO rubric_version (id,tenant_id,question_id,version,status,content_hash,created_by)
SELECT $1,tenant_id,question_id,'frozen-v1','approved',repeat('b',64),created_by FROM review_task WHERE id=$2`, versionID, f.task)
	bookmarkExec(t, admin, `INSERT INTO question_rubric (tenant_id,question_id,rubric_version_id,status,max_score,created_by)
SELECT tenant_id,question_id,$1,'approved',5,created_by FROM review_task WHERE id=$2`, versionID, f.task)
	answer, err := grading.NewPostgresStore(admin).RecordAnswer(t.Context(), f.tenant, f.segment, f.grader,
		grading.RecordAnswerInput{AnswerText: "合成评分答案", Source: "manual_entry"})
	if err != nil {
		t.Fatal(err)
	}
	bookmarkExec(t, admin, `INSERT INTO ai_grade (id,tenant_id,answer_segment_id,question_id,question_no,question_type,
  answer_version,grader_type,rule_version,suggested_score,max_score,confidence,needs_human_review,created_by,
  exam_question_snapshot_id,rubric_version)
SELECT $1,tenant_id,answer_segment_id,question_id,question_no,'short_answer',$3,'llm_subjective','frozen-rule',
  4,5,0.9,true,created_by,$4,'frozen-v1' FROM review_task WHERE id=$2`, candidateID, f.task, answer.ID, snapshotID)
	bookmarkExec(t, admin, `INSERT INTO review_task (id,tenant_id,exam_id,question_id,question_no,answer_segment_id,
  submission_id,anonymous_code,source,status,created_by)
SELECT $1,tenant_id,exam_id,question_id,question_no,answer_segment_id,submission_id,anonymous_code,
  'ai_human_disagreement','pending',created_by FROM review_task WHERE id=$2`, routeTaskID, f.task)
	return snapshotID, routeTaskID, candidateID
}

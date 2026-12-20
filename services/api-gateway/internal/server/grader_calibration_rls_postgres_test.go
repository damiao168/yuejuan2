package server

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/calibration"
	"github.com/google/uuid"
)

func TestGraderCalibrationTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for the grader calibration RLS workflow")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"school_admin", "grader", "teacher"})
	fixture := seedBookmarkPostgresFixture(t, admin)
	ctx := t.Context()

	var questionID, schoolID, submissionID string
	if err := admin.QueryRowContext(ctx, `
SELECT task.question_id::text, exam.school_id::text, task.submission_id::text
FROM review_task task JOIN exam ON exam.tenant_id=task.tenant_id AND exam.id=task.exam_id
WHERE task.tenant_id=$1 AND task.id=$2
`, fixture.tenant, fixture.task).Scan(&questionID, &schoolID, &submissionID); err != nil {
		t.Fatal(err)
	}
	e2eBindPostgresSchoolAdmin(t, admin, "school_admin", schoolID)
	// 校准创建会在事务内重新核对同校、阅卷权限和任教学科，单有任务分派还不足以开启会话。
	bookmarkExec(t, admin, `UPDATE app_user SET teaching_subjects=ARRAY['physics']::text[]
WHERE tenant_id=$1 AND id IN ($2,$3)`, fixture.tenant, fixture.grader, fixture.other)
	bookmarkExec(t, admin, `INSERT INTO user_role (tenant_id,user_id,role_id,data_scope)
SELECT tenant_id,$2,id,'{"scope":"exam_task"}'::jsonb
FROM role WHERE tenant_id=$1 AND code='grader' AND deleted_at IS NULL`, fixture.tenant, fixture.other)

	// 预置一个已独立审批的冻结样本。仅预置校准前的材料，策略、会话、作答和资格都由正式路由写入。
	managerID := e2eLookupUserID(t, admin, "demo", "school_admin")
	approverID := e2eLookupUserID(t, admin, "demo", "tenant_admin")
	profileID, snapshotID := uuid.NewString(), uuid.NewString()
	goldID, cropID, sourceGradeID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	cropHash := strings.Repeat("a", 64)
	bookmarkExec(t, admin, `INSERT INTO subject_profile (id,tenant_id,code,education_stage,subject_code,version)
VALUES ($1,$2,'grader-calibration-rls-fixture','senior','physics',1)`, profileID, fixture.tenant)
	bookmarkExec(t, admin, `
INSERT INTO exam_question_snapshot (id,tenant_id,exam_id,question_id,subject_profile_id,
  subject_profile_version,archetype_code,allowed_evidence_types,risk_tier,profile_snapshot_json,
  archetype_snapshot_json,rubric_snapshot_json,scoring_policy_snapshot_json,content_hash)
VALUES ($1,$2,$3,$4,$5,1,'exact_text','["exact_text"]','R1','{"subject_code":"physics"}','{}','{}','{}',$6)
`, snapshotID, fixture.tenant, fixture.exam, questionID, profileID, strings.Repeat("b", 64))
	bookmarkExec(t, admin, `
INSERT INTO file_asset (id,tenant_id,school_id,exam_id,submission_id,owner_type,owner_id,
  original_name,content_type,size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by)
VALUES ($1::uuid,$2,$3,$4,$5,'answer_segment_crop',$6,'synthetic.png','image/png',1,$7,
  'grader-calibration-rls',$1::text,'private',$8)
`, cropID, fixture.tenant, schoolID, fixture.exam, submissionID, fixture.segment, cropHash, managerID)
	bookmarkExec(t, admin, `
INSERT INTO human_grade (id,tenant_id,review_task_id,answer_segment_id,reviewer_id,score,max_score,grade_round)
VALUES ($1,$2,$3,$4,$5,3,5,'single')
`, sourceGradeID, fixture.tenant, fixture.task, fixture.segment, fixture.grader)
	bookmarkExec(t, admin, `
INSERT INTO grading_gold_paper (id,tenant_id,exam_id,question_id,submission_id,nominated_by)
VALUES ($1,$2,$3,$4,$5,$6)
`, goldID, fixture.tenant, fixture.exam, questionID, submissionID, managerID)
	bookmarkExec(t, admin, `
INSERT INTO grading_gold_paper_version (tenant_id,gold_paper_id,version,exam_question_snapshot_id,reference_score,
  max_score,rubric_snapshot_json,explanation,source_grade_ids_json,nominated_by,approved_by,approved_at,
  frozen_answer_segment_id,frozen_crop_file_asset_id,frozen_crop_sha256,frozen_crop_owner_type,frozen_crop_owner_id)
VALUES ($1,$2,1,$3,3,5,'{}','Synthetic approved sample',jsonb_build_array($4::uuid),$5,$6,now(),
  $7::uuid,$8,$9,'answer_segment_crop',$7::uuid)
`, fixture.tenant, goldID, snapshotID, sourceGradeID, managerID, approverID, fixture.segment, cropID, cropHash)
	bookmarkExec(t, admin, `UPDATE grading_gold_paper SET active_version=1,status='active' WHERE tenant_id=$1 AND id=$2`,
		fixture.tenant, goldID)

	// 真实登录和全部业务请求共用一个受限连接，结尾验证该连接已恢复无作用域。
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	var initialPID int
	if err := runtime.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&initialPID); err != nil {
		t.Fatal(err)
	}
	manager := e2eLoginWithTenant(t, router, "demo", "school_admin", "ChangeMe123!")
	grader := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	peer := e2eLoginWithTenant(t, router, "demo", "teacher", "ChangeMe123!")
	questionPath := "/api/v1/exams/" + fixture.exam + "/questions/" + questionID
	policyBody := story056JSON(t, calibration.PutPolicyInput{
		ArchetypeCode: "exact_text", MaxScore: 5, MinimumSamples: 1, MaximumMAE: 0,
		MinimumExactAgreement: 1, MinimumWithinOneAgreement: 1, MaximumSevereRate: 0,
		SevereErrorThreshold: 2, QualificationValidityDays: 30,
	})
	e2eExpectStatus(t, router, http.MethodPut, questionPath+"/calibration-policy", grader, policyBody, http.StatusForbidden)
	configured := e2ePostJSON(t, router, http.MethodPut, questionPath+"/calibration-policy", manager, policyBody, http.StatusOK)
	policy := configured["policy"].(map[string]any)
	policyID := e2eString(t, policy, "id")
	if policy["question_id"] != questionID || policy["revision"] != float64(1) || policy["minimum_samples"] != float64(1) {
		t.Fatalf("calibration policy was not saved for the selected question: %#v", policy)
	}

	startPath := questionPath + "/calibration-sessions"
	// 同校且具阅卷权限也需要考试分派；已经获派本场的阅卷员只能开启自己的校准。
	noAssignment := e2ePostJSON(t, router, http.MethodPost, startPath, peer, "{}", http.StatusForbidden)
	if noAssignment["error"].(map[string]any)["code"] != "access_scope_forbidden" {
		t.Fatalf("unassigned grader must be rejected by the exam scope: %#v", noAssignment)
	}
	delegateBody := story056JSON(t, calibration.CreateSessionInput{GraderID: fixture.other})
	noDelegation := e2ePostJSON(t, router, http.MethodPost, startPath, grader, delegateBody, http.StatusForbidden)
	if noDelegation["error"].(map[string]any)["code"] != "forbidden" {
		t.Fatalf("the assigned grader must be denied when starting a session for someone else: %#v", noDelegation)
	}
	// 单独授予操作权限仍不能代替学校管理范围。同一请求下的考试分派只允许本人开启。
	var permissionID string
	if err := admin.QueryRowContext(ctx, `
INSERT INTO role_permission (tenant_id,role_id,permission_id)
SELECT r.tenant_id,r.id,p.id FROM role r
JOIN permission p ON p.tenant_id=r.tenant_id AND p.code='review:manage' AND p.deleted_at IS NULL
WHERE r.tenant_id=$1 AND r.code='grader' AND r.deleted_at IS NULL
RETURNING id::text`, fixture.tenant).Scan(&permissionID); err != nil {
		t.Fatal(err)
	}
	e2eExpectStatus(t, router, http.MethodPost, startPath, grader, delegateBody, http.StatusForbidden)
	bookmarkExec(t, admin, `DELETE FROM role_permission WHERE tenant_id=$1 AND id=$2`, fixture.tenant, permissionID)

	created := e2eExpectStatus(t, router, http.MethodPost, startPath, grader, "{}", http.StatusCreated)
	var started struct {
		Session calibration.Session `json:"session"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	session := started.Session
	if session.ID == "" || session.GraderID != fixture.grader || session.SnapshotID != snapshotID ||
		session.Status != calibration.SessionInProgress || len(session.Samples) != 1 {
		t.Fatalf("calibration session did not retain the assigned grader and frozen sample: %+v", session)
	}
	sessionPath := "/api/v1/calibration-sessions/" + session.ID
	sample := session.Samples[0]
	if sample.GoldPaperID != goldID || sample.GoldVersion != 1 || sample.MaxScore != 5 || sample.Question == nil ||
		sample.Question.ID != questionID || sample.AnswerImageURL != sessionPath+"/samples/"+goldID+"/image" ||
		strings.Contains(created.Body.String(), `"reference_score"`) {
		t.Fatalf("unexpected calibration sample or reference score disclosure: %s", created.Body.String())
	}
	delegated := e2ePostJSON(t, router, http.MethodPost, startPath, manager, delegateBody, http.StatusCreated)["session"].(map[string]any)
	delegatedID := e2eString(t, delegated, "id")
	if delegatedID == session.ID || delegated["grader_id"] != fixture.other ||
		delegated["status"] != string(calibration.SessionInProgress) {
		t.Fatalf("school administrator did not receive a separate delegated session: %#v", delegated)
	}
	e2eExpectStatus(t, router, http.MethodGet, sessionPath, peer, "", http.StatusForbidden)

	attemptBody := story056JSON(t, calibration.SubmitAttemptInput{GoldPaperID: goldID, SubmittedScore: 3})
	e2eExpectStatus(t, router, http.MethodPost, sessionPath+"/attempts", peer, attemptBody, http.StatusForbidden)
	result := e2eExpectStatus(t, router, http.MethodPost, sessionPath+"/attempts", grader, attemptBody, http.StatusOK)
	var completed struct {
		Attempt       calibration.Attempt       `json:"attempt"`
		Session       calibration.Session       `json:"session"`
		Qualification calibration.Qualification `json:"qualification"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &completed); err != nil {
		t.Fatal(err)
	}
	if completed.Attempt.ID == "" || completed.Attempt.SessionID != session.ID || completed.Attempt.GoldPaperID != goldID ||
		completed.Attempt.SubmittedScore != 3 || completed.Session.ID != session.ID ||
		completed.Session.Status != calibration.SessionPassed || completed.Session.SubmittedCount != 1 ||
		completed.Qualification.ID == "" || completed.Qualification.Status != calibration.QualificationQualified ||
		completed.Qualification.CalibrationSessionID != session.ID || completed.Qualification.Metrics.SampleCount != 1 ||
		completed.Qualification.Metrics.ExactAgreement != 1 {
		t.Fatalf("last attempt did not persist the completed session and qualification: %s", result.Body.String())
	}
	persisted := e2eGetJSON(t, router, questionPath+"/grader-qualification", grader, http.StatusOK)["qualification"].(map[string]any)
	if persisted["id"] != completed.Qualification.ID || persisted["grader_id"] != fixture.grader ||
		persisted["gold_set_hash"] != session.GoldSetHash || persisted["status"] != string(calibration.QualificationQualified) {
		t.Fatalf("qualification was not visible to the same grader: %#v", persisted)
	}

	var finalPID, visible int
	var tenantSetting string
	if err := runtime.QueryRowContext(ctx, `
SELECT pg_backend_pid(), current_setting('edugrade.tenant_id'),
  (SELECT count(*) FROM grader_calibration_policy WHERE id=$1)
  + (SELECT count(*) FROM grader_calibration_session WHERE id IN ($2,$5))
  + (SELECT count(*) FROM grader_calibration_attempt WHERE id=$3)
  + (SELECT count(*) FROM grader_question_qualification WHERE id=$4)
`, policyID, session.ID, completed.Attempt.ID, completed.Qualification.ID, delegatedID).Scan(&finalPID, &tenantSetting, &visible); err != nil {
		t.Fatal(err)
	}
	if finalPID != initialPID || tenantSetting != "unscoped" || visible != 0 {
		t.Fatalf("reused connection pid=%d/%d tenant=%q visible=%d", initialPID, finalPID, tenantSetting, visible)
	}
}

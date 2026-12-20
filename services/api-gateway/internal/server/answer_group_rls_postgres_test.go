package server

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/grading"
	"github.com/google/uuid"
)

func TestAnswerGroupTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for the answer group RLS workflow")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"school_admin", "teacher"})
	fixture := seedBookmarkPostgresFixture(t, admin)
	ctx := t.Context()
	var questionID, schoolID string
	if err := admin.QueryRowContext(ctx, `
SELECT segment.question_id::text, exam.school_id::text
FROM answer_segment segment JOIN exam ON exam.id=$2 AND exam.tenant_id=segment.tenant_id
WHERE segment.id=$1
`, fixture.segment, fixture.exam).Scan(&questionID, &schoolID); err != nil {
		t.Fatal(err)
	}
	e2eBindPostgresSchoolAdmin(t, admin, "school_admin", schoolID)

	// 只使用正式表和外键。分组读取冻结题型，短答案以既有人工录入入口写入。
	profile, snapshot := uuid.NewString(), uuid.NewString()
	bookmarkExec(t, admin, `
INSERT INTO subject_profile (id,tenant_id,code,education_stage,subject_code,version)
VALUES ($1,$2,'group-rls-fixture','senior','physics',1)`, profile, fixture.tenant)
	bookmarkExec(t, admin, `
INSERT INTO exam_question_snapshot (id,tenant_id,exam_id,question_id,subject_profile_id,
  subject_profile_version,archetype_code,allowed_evidence_types,risk_tier,profile_snapshot_json,
  archetype_snapshot_json,rubric_snapshot_json,scoring_policy_snapshot_json,content_hash)
VALUES ($1,$2,$3,$4,$5,1,'exact_text','[]','R1','{}','{}','{}','{}',$6)`,
		snapshot, fixture.tenant, fixture.exam, questionID, profile, strings.Repeat("a", 64))
	// 单条样本会被算法标记为离群，必须单独阅卷。两份相同的答案用于验证可确认的正常组。
	otherSubmission, otherAsset, otherPage, otherSegment := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	bookmarkExec(t, admin, `INSERT INTO submission (id,tenant_id,exam_id,source_type,status,collected_by)
VALUES ($1,$2,$3,'manual_import','created',$4)`, otherSubmission, fixture.tenant, fixture.exam, fixture.grader)
	bookmarkExec(t, admin, `INSERT INTO file_asset (id,tenant_id,school_id,exam_id,submission_id,owner_type,owner_id,
  original_name,content_type,size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by)
VALUES ($1::uuid,$2,$3,$4,$5::uuid,'submission_page',$5::uuid,'synthetic.png','image/png',1,$6,'group-tests',$1::text,'private',$7)`,
		otherAsset, fixture.tenant, schoolID, fixture.exam, otherSubmission, strings.Repeat("b", 64), fixture.grader)
	bookmarkExec(t, admin, `INSERT INTO submission_page (id,tenant_id,submission_id,file_asset_id,page_no,status)
VALUES ($1,$2,$3,$4,1,'accepted')`, otherPage, fixture.tenant, otherSubmission, otherAsset)
	bookmarkExec(t, admin, `INSERT INTO answer_segment (id,tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status)
VALUES ($1,$2,$3,$4,$5,'Q1','{"x":0.1,"y":0.1,"w":0.5,"h":0.5}','manual','accepted')`,
		otherSegment, fixture.tenant, otherSubmission, otherPage, questionID)
	segments := []string{fixture.segment, otherSegment}
	grader := grading.NewPostgresStore(admin)
	for _, segment := range segments {
		if _, err := grader.RecordAnswer(ctx, fixture.tenant, segment, fixture.grader,
			grading.RecordAnswerInput{AnswerText: "ATP", Source: "manual_entry"}); err != nil {
			t.Fatal(err)
		}
	}

	// 正式路由使用单连接受限池。每次请求都必须重新绑定认证租户，之后要恢复无作用域。
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	token := e2eLoginWithTenant(t, router, "demo", "school_admin", "ChangeMe123!")
	questionPath := "/api/v1/exams/" + fixture.exam + "/questions/" + questionID + "/answer-groups"
	e2eExpectStatus(t, router, http.MethodGet, questionPath+"/summary", "", "", http.StatusUnauthorized)
	groups := e2ePostJSON(t, router, http.MethodPost, questionPath+"/build", token, `{}`, http.StatusCreated)["answer_groups"].([]any)
	if len(groups) != 1 {
		t.Fatalf("expected one group, got %#v", groups)
	}
	group := groups[0].(map[string]any)
	groupID := e2eString(t, group, "id")
	if group["member_count"] != float64(len(segments)) || group["exam_question_snapshot_id"] != snapshot {
		t.Fatalf("wrong grouped member or snapshot: %#v", group)
	}
	path := "/api/v1/answer-groups/" + groupID
	summaries := e2eGetJSON(t, router, questionPath+"/summary?limit=1", token, http.StatusOK)["answer_group_summaries"].([]any)
	if len(summaries) != 1 || summaries[0].(map[string]any)["id"] != groupID {
		t.Fatalf("summary did not contain the existing group: %#v", summaries)
	}
	loaded := e2eGetJSON(t, router, path, token, http.StatusOK)["answer_group"].(map[string]any)
	members := make(map[string]bool)
	for _, item := range loaded["members"].([]any) {
		members[e2eString(t, item.(map[string]any), "segment_id")] = true
	}
	if loaded["id"] != groupID || len(members) != len(segments) || !members[fixture.segment] || !members[otherSegment] {
		t.Fatalf("group did not return its persisted members: %#v", loaded)
	}
	teacher := e2eLoginWithTenant(t, router, "demo", "teacher", "ChangeMe123!")
	e2eExpectStatus(t, router, http.MethodGet, path, teacher, "", http.StatusForbidden)

	for _, segment := range segments {
		e2ePostJSON(t, router, http.MethodPut, path+"/samples/"+segment, token, `{"outcome":"accepted"}`, http.StatusOK)
	}
	ready := e2ePostJSON(t, router, http.MethodPut, path+"/decision", token,
		`{"score_candidate":{"score":2},"rubric_selection":{"P1":"matched"},"expected_revision":0}`, http.StatusOK)["answer_group"].(map[string]any)
	if ready["can_confirm"] != true || ready["reviewed_sample_count"] != float64(len(segments)) {
		t.Fatalf("sample and decision did not make the group ready: %#v", ready)
	}
	confirmed := e2ePostJSON(t, router, http.MethodPost, path+"/confirm", token, `{"expected_revision":1}`, http.StatusOK)
	active := confirmed["automation_candidates"].([]any)
	activeIDs := make(map[string]bool)
	for _, item := range active {
		candidate := item.(map[string]any)
		if candidate["status"] != "active" {
			t.Fatalf("candidate was not active: %#v", candidate)
		}
		activeIDs[e2eString(t, candidate, "id")] = true
	}
	if len(activeIDs) != len(segments) {
		t.Fatalf("confirmation did not create one candidate per member: %#v", active)
	}
	decision := confirmed["answer_group"].(map[string]any)["decision"].(map[string]any)
	reference := e2eString(t, decision, "rollback_reference")
	reverted := e2ePostJSON(t, router, http.MethodPost, path+"/rollback", token,
		fmt.Sprintf(`{"rollback_reference":%q,"reason":"synthetic scope review"}`, reference), http.StatusOK)
	rolledBack := reverted["automation_candidates"].([]any)
	for _, item := range rolledBack {
		candidate := item.(map[string]any)
		id := e2eString(t, candidate, "id")
		if !activeIDs[id] || candidate["status"] != "rolled_back" {
			t.Fatalf("rollback did not retire the original candidate: %#v", candidate)
		}
		delete(activeIDs, id)
	}
	if len(activeIDs) != 0 {
		t.Fatalf("rollback left active candidates: %#v", activeIDs)
	}

	var visible int
	if err := runtime.QueryRowContext(ctx, `SELECT count(*) FROM answer_group WHERE id=$1`, groupID).Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("unscoped reused connection returned %d groups: %v", visible, err)
	}
	var projected, candidates, finalGrades int
	if err := admin.QueryRowContext(ctx, `
SELECT (SELECT count(DISTINCT log.action) FROM audit_log log JOIN audit_log_scope scope ON scope.audit_id=log.id
        WHERE log.tenant_id=$1 AND scope.school_id=$3 AND scope.exam_id=$4
          AND ((log.target_type='question' AND log.target_id=$5 AND log.action='answer_group.built')
            OR (log.target_type='answer_group' AND log.target_id=$2
              AND log.action IN ('answer_group.sample_reviewed','answer_group.decision_saved','answer_group.confirmed','answer_group.rolled_back')))),
       (SELECT count(*) FROM answer_group_automation_candidate WHERE tenant_id=$1 AND group_id=$2 AND status='rolled_back'),
       (SELECT count(*) FROM final_grade WHERE tenant_id=$1 AND exam_id=$4)
`, fixture.tenant, groupID, schoolID, fixture.exam, questionID).Scan(&projected, &candidates, &finalGrades); err != nil || projected != 5 || candidates != len(segments) || finalGrades != 0 {
		t.Fatalf("projected events=%d rolled-back candidates=%d final grades=%d err=%v", projected, candidates, finalGrades, err)
	}
}

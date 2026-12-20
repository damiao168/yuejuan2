package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/backmark"
	"edugrade-enterprise/services/api-gateway/internal/grading"
	"github.com/google/uuid"
)

func TestBackmarkTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for the backmark RLS workflow")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"school_admin", "grader", "teacher"})
	fixture := seedBookmarkPostgresFixture(t, admin)
	ctx := t.Context()

	var questionID, schoolID string
	if err := admin.QueryRowContext(ctx, `
SELECT task.question_id::text, exam.school_id::text
FROM review_task task JOIN exam ON exam.tenant_id=task.tenant_id AND exam.id=task.exam_id
WHERE task.tenant_id=$1 AND task.id=$2
`, fixture.tenant, fixture.task).Scan(&questionID, &schoolID); err != nil {
		t.Fatal(err)
	}
	e2eBindPostgresSchoolAdmin(t, admin, "school_admin", schoolID)
	// 回评必须派给同校且具该考试学科的阅卷岗位。教师账号本身不能作为合格回评人。
	bookmarkExec(t, admin, `UPDATE app_user SET teaching_subjects=ARRAY['physics']::text[]
WHERE tenant_id=$1 AND id=$2`, fixture.tenant, fixture.other)
	bookmarkExec(t, admin, `INSERT INTO user_role (tenant_id,user_id,role_id,data_scope)
SELECT tenant_id,$2,id,'{"scope":"exam_task"}'::jsonb
FROM role WHERE tenant_id=$1 AND code='grader' AND deleted_at IS NULL`, fixture.tenant, fixture.other)

	// 回评读考试的冻结量规并校验其分值。来源任务须先有已提交的人工作答评分，才会进入回评预览。
	profileID, snapshotID, rubricID, originalGradeID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	bookmarkExec(t, admin, `INSERT INTO subject_profile (id,tenant_id,code,education_stage,subject_code,version)
VALUES ($1,$2,'backmark-rls-fixture','senior','physics',1)`, profileID, fixture.tenant)
	bookmarkExec(t, admin, `
INSERT INTO exam_question_snapshot (id,tenant_id,exam_id,question_id,subject_profile_id,
  subject_profile_version,archetype_code,allowed_evidence_types,risk_tier,profile_snapshot_json,
  archetype_snapshot_json,rubric_snapshot_json,scoring_policy_snapshot_json,content_hash)
VALUES ($1,$2,$3,$4,$5,1,'exact_text','[]','R1','{}','{}',
  jsonb_build_object('id',$6::text,'version','v1','status','approved','max_score',5,
    'points',jsonb_build_array(jsonb_build_object('id','frozen-point','description','判断依据','score',5,'required',true)),
    'deductions','[]'::jsonb,'examples','[]'::jsonb),'{}',$7)
`, snapshotID, fixture.tenant, fixture.exam, questionID, profileID, rubricID, strings.Repeat("a", 64))
	const answerText = "合成回评答案"
	if _, err := grading.NewPostgresStore(admin).RecordAnswer(ctx, fixture.tenant, fixture.segment, fixture.grader,
		grading.RecordAnswerInput{AnswerText: answerText, Source: "manual_entry"}); err != nil {
		t.Fatal(err)
	}
	bookmarkExec(t, admin, `INSERT INTO human_grade
  (id,tenant_id,review_task_id,answer_segment_id,reviewer_id,score,max_score,grade_round)
VALUES ($1,$2,$3,$4,$5,3,5,'single')`, originalGradeID, fixture.tenant, fixture.task, fixture.segment, fixture.grader)
	bookmarkExec(t, admin, `UPDATE review_task SET status='submitted' WHERE tenant_id=$1 AND id=$2`, fixture.tenant, fixture.task)

	// 正式路由共用一个无旁路权限的连接。交替请求后在原连接上验证作用域已清理。
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	var initialPID int
	if err := runtime.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&initialPID); err != nil {
		t.Fatal(err)
	}
	manager := e2eLoginWithTenant(t, router, "demo", "school_admin", "ChangeMe123!")
	assignee := e2eLoginWithTenant(t, router, "demo", "teacher", "ChangeMe123!")
	original := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	questionPath := "/api/v1/exams/" + fixture.exam + "/questions/" + questionID
	selector := fmt.Sprintf(`{"task_ids":[%q]}`, fixture.task)
	preview := e2ePostJSON(t, router, http.MethodPost, questionPath+"/backmark-preview", manager,
		fmt.Sprintf(`{"selector":%s}`, selector), http.StatusOK)["preview"].(map[string]any)
	if preview["affected_count"] != float64(1) {
		t.Fatalf("preview did not select the completed source task: %#v", preview)
	}
	createBody := fmt.Sprintf(`{"selector_hash":%q,"source_incident_id":"synthetic-backmark-rls","selector":%s,"policy":{"disposition":"confirm"},"reassigned_to":%q}`,
		e2eString(t, preview, "selector_hash"), selector, fixture.other)
	created := e2ePostJSON(t, router, http.MethodPost, questionPath+"/backmark-batches", manager, createBody, http.StatusCreated)["backmark"].(map[string]any)
	batchID := e2eString(t, created["batch"].(map[string]any), "id")
	items := created["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected one backmark item, got %d", len(items))
	}
	item := items[0].(map[string]any)
	itemID := e2eString(t, item, "id")
	if item["review_task_id"] != fixture.task || item["original_grade_id"] != originalGradeID || item["reassigned_to"] != fixture.other {
		t.Fatalf("backmark did not retain source and assignee: %#v", item)
	}
	path := "/api/v1/backmark-items/" + itemID
	e2eExpectStatus(t, router, http.MethodPost, path+"/claim", original, "{}", http.StatusForbidden)
	claimed := e2ePostJSON(t, router, http.MethodPost, path+"/claim", assignee, "{}", http.StatusOK)["backmark_item"].(map[string]any)
	if claimed["status"] != backmark.ItemInProgress || claimed["revision"] != float64(2) {
		t.Fatalf("claim did not advance the item: %#v", claimed)
	}
	e2eExpectStatus(t, router, http.MethodGet, path+"/context", original, "", http.StatusForbidden)
	response := e2eExpectStatus(t, router, http.MethodGet, path+"/context", assignee, "", http.StatusOK)
	var blind struct {
		Context backmark.GraderContext `json:"backmark_context"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &blind); err != nil {
		t.Fatal(err)
	}
	work := blind.Context
	if work.Item.ID != itemID || work.ExpectedRevision != 2 || work.Question.ID != questionID ||
		work.Answer.RawAnswer != answerText || work.Answer.SegmentImageURL != path+"/segment-image" ||
		work.FrozenRubric.ID != rubricID || len(work.FrozenRubric.Points) != 1 || work.FrozenRubric.Points[0].ID != "frozen-point" {
		t.Fatalf("blind context did not retain the current claim and frozen evidence: %+v", work)
	}
	for _, forbidden := range []string{fixture.task, fixture.grader, originalGradeID, `"original_score"`, `"submission_id"`, `"student_id"`} {
		if strings.Contains(response.Body.String(), forbidden) {
			t.Fatalf("blind context disclosed %q: %s", forbidden, response.Body.String())
		}
	}

	submitBody := fmt.Sprintf(`{"expected_revision":%d,"score":4,"rubric_selections":[{"point_id":"frozen-point","score":4}]}`, work.ExpectedRevision)
	e2eExpectStatus(t, router, http.MethodPost, path+"/submit", original, submitBody, http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodPost, path+"/submit", assignee,
		strings.Replace(submitBody, "frozen-point", "unknown-point", 1), http.StatusBadRequest)
	submitted := e2ePostJSON(t, router, http.MethodPost, path+"/submit", assignee, submitBody, http.StatusCreated)
	grade := submitted["backmark_grade"].(map[string]any)
	gradeID := e2eString(t, grade, "id")
	if grade["reviewer_id"] != fixture.other || grade["score"] != float64(4) ||
		submitted["backmark_item"].(map[string]any)["status"] != backmark.ItemDiffReady {
		t.Fatalf("submit did not record the independent candidate: %#v", submitted)
	}

	var finalPID, visible int
	var tenantSetting string
	if err := runtime.QueryRowContext(ctx, `
SELECT pg_backend_pid(), current_setting('edugrade.tenant_id'),
       (SELECT count(*) FROM backmark_batch WHERE id=$1)
       + (SELECT count(*) FROM backmark_item WHERE id=$2)
       + (SELECT count(*) FROM backmark_grade WHERE id=$3)
`, batchID, itemID, gradeID).Scan(&finalPID, &tenantSetting, &visible); err != nil {
		t.Fatal(err)
	}
	if finalPID != initialPID || tenantSetting != "unscoped" || visible != 0 {
		t.Fatalf("reused connection pid=%d/%d tenant=%q visible=%d", initialPID, finalPID, tenantSetting, visible)
	}
	var originalScore, candidateScore float64
	var humanGrades, officialGrades int
	if err := admin.QueryRowContext(ctx, `
SELECT original.score::float8, candidate.score::float8,
       (SELECT count(*) FROM human_grade WHERE tenant_id=i.tenant_id AND review_task_id=i.review_task_id),
       (SELECT count(*) FROM question_grade WHERE tenant_id=i.tenant_id AND exam_id=b.exam_id)
       + (SELECT count(*) FROM final_grade WHERE tenant_id=i.tenant_id AND exam_id=b.exam_id)
FROM backmark_item i
JOIN backmark_batch b ON b.tenant_id=i.tenant_id AND b.id=i.batch_id
JOIN human_grade original ON original.tenant_id=i.tenant_id AND original.id=i.original_grade_id
JOIN backmark_grade candidate ON candidate.tenant_id=i.tenant_id AND candidate.id=i.new_grade_id AND candidate.backmark_item_id=i.id
WHERE i.tenant_id=$1 AND i.id=$2 AND candidate.id=$3 AND candidate.reviewer_id=$4
`, fixture.tenant, itemID, gradeID, fixture.other).Scan(&originalScore, &candidateScore, &humanGrades, &officialGrades); err != nil {
		t.Fatal(err)
	}
	if originalScore != 3 || candidateScore != 4 || humanGrades != 1 || officialGrades != 0 {
		t.Fatalf("original=%v candidate=%v human grades=%d official grades=%d", originalScore, candidateScore, humanGrades, officialGrades)
	}
}

package grading

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPostgresGradeHistorySelectsPlanRunGradeAndFrozenSnapshot(t *testing.T) {
	ctx, db := newOMRRetryFixture(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	tenant, otherTenant, exam, otherExam := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	actor, question, submission, page := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	segment, otherSegment, otherQuestion := uuid.NewString(), uuid.NewString(), uuid.NewString()
	const input = "abcde123-0000-4000-8000-000000000001"
	sharedInput, wrongInput := uuid.NewString(), uuid.NewString()
	oldSnapshot, currentSnapshot := uuid.NewString(), uuid.NewString()
	stamp := time.Date(2026, 11, 26, 8, 30, 0, 123000, time.UTC)
	exec(`INSERT INTO submission(id,tenant_id,exam_id,candidate_no,source_type,status,collected_by)
VALUES($1,$2,$3,'1','manual_import','created',$4)`, submission, tenant, exam, actor)
	// 从正式列表入口取计划，除两个量规版本外，页面和题目信息也必须齐全。
	for _, table := range []string{"submission_page", "page_registration_run", "question_answer_key", "scoring_rule"} {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(`INSERT INTO question(id,tenant_id,exam_id,question_no,question_type,score,sort_order,status)
VALUES($1,$2,$3,'1','calculation',5,1,'active')`, question, tenant, exam)
	exec(`INSERT INTO submission_page(id,tenant_id,submission_id,file_asset_id,page_no,status)
VALUES($1,$2,$3,$4,1,'accepted')`, page, tenant, submission, uuid.NewString())
	for _, row := range [][2]string{{segment, question}, {otherSegment, otherQuestion}} {
		exec(`INSERT INTO answer_segment(id,tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status)
VALUES($1,$2,$3,$4,$5,'1','{"x":0,"y":0,"width":1,"height":1}','manual','accepted')`, row[0], tenant, submission, page, row[1])
	}
	exec(`INSERT INTO answer_input_version(id,tenant_id,answer_segment_id,submission_id,crop_file_asset_id,crop_sha256,template_content_hash,answer_scope,members_json,input_hash)
VALUES($1,$2,$3,$4,$5,repeat('a',64),repeat('b',64),'question','[{}]',repeat('c',64))`, input, tenant, segment, submission, uuid.NewString())
	// 共区输入挂在另一题块上。只有同一冻结成员同时绑定当前题块和题目时，才可使用它评分。
	for _, row := range [][3]string{{sharedInput, question, "d"}, {wrongInput, otherQuestion, "f"}} {
		exec(`INSERT INTO answer_input_version(id,tenant_id,answer_segment_id,submission_id,crop_file_asset_id,crop_sha256,template_content_hash,answer_scope,members_json,input_hash)
VALUES($1,$2,$3,$4,$5,repeat('a',64),repeat('b',64),'grading_group',jsonb_build_array(
 jsonb_build_object('answer_segment_id',$3::uuid,'question_id',$6::uuid),
 jsonb_build_object('answer_segment_id',$7::uuid,'question_id',$8::uuid)),repeat($9,64))`,
			row[0], tenant, otherSegment, submission, uuid.NewString(), otherQuestion, segment, row[1], row[2])
	}
	for index, id := range []string{oldSnapshot, currentSnapshot} {
		exec(`INSERT INTO exam_question_snapshot(id,tenant_id,exam_id,question_id,subject_profile_id,subject_profile_version,archetype_code,allowed_evidence_types,risk_tier,profile_snapshot_json,archetype_snapshot_json,rubric_snapshot_json,scoring_policy_snapshot_json,content_hash,snapshot_version)
VALUES($1,$2,$3,$4,$5,1,'exact_text','[]','R2','{}','{}','{}','{}',repeat('e',64),$6)`, id, tenant, exam, question, uuid.NewString(), index+1)
	}

	oldPlan, newerPlan, outsidePlan, earlierPlan := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, plan := range []struct {
		id, tenant, exam string
		createdAt        time.Time
	}{
		{oldPlan, tenant, exam, stamp},
		{newerPlan, tenant, exam, stamp.Add(time.Minute)},
		{outsidePlan, otherTenant, otherExam, stamp.Add(time.Hour)},
		{earlierPlan, tenant, exam, stamp.Add(-time.Hour)},
	} {
		exec(`INSERT INTO scoring_run(id,tenant_id,exam_id,idempotency_key,status,total_count,queued_count,started_by,created_at)
VALUES($1,$2,$3,$1::uuid::text,'needs_review',1,0,$4,$5)`, plan.id, plan.tenant, plan.exam, actor, plan.createdAt)
	}
	oldRun, newerRun, oldGrade, newerGrade := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	sharedRun, invalidRun, sharedGrade, invalidGrade := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, run := range [][4]string{{oldRun, oldSnapshot, oldGrade, input}, {newerRun, currentSnapshot, newerGrade, input},
		{sharedRun, oldSnapshot, sharedGrade, sharedInput}, {invalidRun, oldSnapshot, invalidGrade, wrongInput}} {
		exec(`INSERT INTO subjective_grading_run(id,tenant_id,answer_segment_id,answer_version,question_id,exam_question_snapshot_id,rubric_version,model_version,prompt_version,request_id,status,grade_id,input_version_id,input_mode,input_protocol,image_context_json)
VALUES($1,$2,$3,$4::uuid::text,$5,$6,'frozen','model','prompt',$1::uuid::text,'succeeded',$7,$4::uuid,'image','grading-image-v3','{"ReferenceContext":{"solution_text":"冻结解答"}}')`,
			run[0], tenant, segment, run[3], question, run[1], run[2])
	}
	oldItem, currentItem, wrongRunItem, otherTenantItem := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	sharedItem, invalidItem := uuid.NewString(), uuid.NewString()
	for _, item := range []struct {
		id, tenant, plan, snapshot, run, input string
		generation                             int
	}{
		{oldItem, tenant, oldPlan, oldSnapshot, oldRun, input, 1},
		{currentItem, tenant, newerPlan, currentSnapshot, newerRun, input, 1},
		{wrongRunItem, tenant, earlierPlan, oldSnapshot, newerRun, input, 1},
		{otherTenantItem, otherTenant, outsidePlan, oldSnapshot, oldRun, input, 1},
		{sharedItem, tenant, earlierPlan, oldSnapshot, sharedRun, sharedInput, 2},
		{invalidItem, tenant, earlierPlan, oldSnapshot, invalidRun, wrongInput, 3},
	} {
		exec(`INSERT INTO scoring_run_item(id,tenant_id,scoring_run_id,answer_segment_id,question_id,plan_generation,input_version_id,assessment_snapshot_id,route,stage,processing_status,decision_status,subjective_run_id)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,'image_ai','done','succeeded','suggestion_ready',$9)`,
			item.id, item.tenant, item.plan, segment, question, item.generation, item.input, item.snapshot, item.run)
	}
	const insertGrade = `INSERT INTO ai_grade(id,tenant_id,answer_segment_id,question_id,question_no,question_type,answer_version,exam_question_snapshot_id,grader_type,rule_version,suggested_score,max_score,confidence,needs_human_review,raw_output,created_by,status,rubric_version,delivery_mode,subjective_grading_run_id,created_at)
SELECT id,$1,$2,$3,'1','calculation',$4::uuid::text,$5,'llm_subjective','frozen',4,5,0.95,true,
  jsonb_build_object('schema_version','grading-image-v3','input_version_id',$4::uuid::text,'assessment_snapshot_id',$5::uuid::text),
  $6,'succeeded','frozen','teacher_suggestion',$7,$8::timestamptz
FROM `
	exec(insertGrade+`(VALUES($9::uuid)) ids(id)`, tenant, segment, question, input, oldSnapshot, actor, oldRun, stamp, oldGrade)
	exec(insertGrade+`(VALUES($9::uuid)) ids(id)`, tenant, segment, question, input, currentSnapshot, actor, newerRun, stamp.Add(time.Hour), newerGrade)
	exec(insertGrade+`(VALUES($9::uuid)) ids(id)`, tenant, segment, question, sharedInput, oldSnapshot, actor, sharedRun, stamp, sharedGrade)
	exec(insertGrade+`(VALUES($9::uuid)) ids(id)`, tenant, segment, question, wrongInput, oldSnapshot, actor, invalidRun, stamp, invalidGrade)
	// 干扰记录既有同一运行重复建议，也有相同作答和不同快照的较新运行。唯一选择仍来自运行的 grade_id。
	exec(insertGrade+`(SELECT gen_random_uuid() FROM generate_series(1,110)) ids(id)`,
		tenant, segment, question, input, oldSnapshot, actor, oldRun, stamp.Add(time.Minute))
	exec(`UPDATE ai_grade SET suggested_score=1 WHERE tenant_id=$1 AND subjective_grading_run_id=$2 AND id<>$3`,
		tenant, oldRun, oldGrade)

	store := NewPostgresStore(db)
	handler := NewHandler(store, NewEngine(), nil)
	head := readGradeHistory(t, handler, tenant, segment, "?limit=100")
	if len(head.Grades) != 100 || !head.HasMore {
		t.Fatalf("history head count=%d more=%v", len(head.Grades), head.HasMore)
	}
	for _, result := range [][2]string{{oldItem, oldGrade}, {currentItem, newerGrade}, {sharedItem, sharedGrade}} {
		exact := readGradeHistory(t, handler, tenant, segment, "?scoring_run_item_id="+result[0])
		if len(exact.Grades) != 1 || exact.Grades[0].ID != result[1] || exact.ScoringRunItemID != result[0] ||
			exact.HasMore || exact.NextCursor != "" {
			t.Fatalf("scoring item %s returned %+v", result[0], exact)
		}
		basis, ok := exact.Grades[0].RawOutput["scoring_basis"].(map[string]any)
		if !ok || basis["solution_text"] != "冻结解答" {
			t.Fatalf("missing frozen basis: %v", basis)
		}
	}
	for _, wrong := range [][2]string{{segment, wrongRunItem}, {segment, otherTenantItem}, {otherSegment, oldItem}, {segment, invalidItem}} {
		exact := readGradeHistory(t, handler, tenant, wrong[0], "?scoring_run_item_id="+wrong[1])
		if exact.Grades == nil || len(exact.Grades) != 0 || exact.ScoringRunItemID != wrong[1] {
			t.Fatalf("unbound scoring item returned %+v", exact)
		}
	}
	detail, err := store.GetScoringRunDetail(ctx, tenant, oldPlan)
	if err != nil || len(detail.Items) != 1 || detail.Items[0].ScoringRunItemID != oldItem || detail.Items[0].AssessmentSnapshotID != oldSnapshot ||
		detail.Items[0].Score == nil || *detail.Items[0].Score != 4 {
		t.Fatalf("historical plan projected incorrect selection: %+v %v", detail.Items, err)
	}
	current, err := store.GetExamAutomationResults(ctx, tenant, exam)
	if err != nil || len(current.Items) != 1 || current.Items[0].ScoringRunItemID != currentItem || current.Items[0].AssessmentSnapshotID != currentSnapshot {
		t.Fatalf("current plan projected incorrect selection: %+v %v", current.Items, err)
	}
	// 最新建议没有随结果保存评分依据。版本不匹配时应保留建议本身，但不能从运行补入依据。
	for _, version := range []string{"legacy", "", strings.ToUpper(input), strings.ReplaceAll(input, "-", ""), "{" + input + "}", wrongInput, input} {
		exec(`UPDATE ai_grade SET answer_version=$1 WHERE id=$2`, version, newerGrade)
		first := readGradeHistory(t, handler, tenant, segment, "?limit=1")
		if len(first.Grades) != 1 || first.Grades[0].ID != newerGrade {
			t.Fatalf("history lost the latest suggestion for version %q: %+v", version, first)
		}
		basis, exists := first.Grades[0].RawOutput["scoring_basis"]
		if version == input {
			if frozen, ok := basis.(map[string]any); !ok || frozen["solution_text"] != "冻结解答" {
				t.Fatalf("canonical version did not recover frozen basis: %v", basis)
			}
		} else if exists {
			t.Fatalf("unrelated version %q acquired frozen basis: %v", version, basis)
		}
	}
}

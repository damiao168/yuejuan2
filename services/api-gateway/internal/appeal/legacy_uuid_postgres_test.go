package appeal

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
	"github.com/google/uuid"
)

func TestPostgresAppealRejectsNoncanonicalIDsBeforeQuery(t *testing.T) {
	// 即使数据库能解析带大括号的 UUID，也不能用这种写法读写记录或绕过考试锁。
	store := NewPostgresStore(nil)
	ctx := t.Context()
	tenant, actor := uuid.NewString(), uuid.NewString()
	for _, id := range []string{"invalid", "{" + uuid.NewString() + "}"} {
		if _, err := store.GetAppeal(ctx, tenant, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("get: %v", err)
		}
		if _, err := store.AssignAppeal(ctx, tenant, id, actor, AssignAppealInput{AssignedTo: actor, ExpectedRevision: 1}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("assign: %v", err)
		}
		if _, err := store.SubmitRecommendation(ctx, tenant, id, actor, SubmitRecommendationInput{
			Recommendation: "accept", Reason: "fixture", ExpectedRevision: 1,
		}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("recommend: %v", err)
		}
		if _, _, err := store.ReviewAppeal(ctx, tenant, id, actor, ReviewAppealInput{Status: "under_review", ExpectedRevision: 1}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("review: %v", err)
		}
		if _, err := store.CloseAppeal(ctx, tenant, id, actor, CloseAppealInput{Reason: "fixture", ExpectedRevision: 1}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("close: %v", err)
		}
		for _, input := range []CreateAppealInput{
			{ExamID: id, StudentID: actor, TargetType: "exam", Reason: "fixture"},
			{ExamID: tenant, StudentID: id, TargetType: "exam", Reason: "fixture"},
			{ExamID: tenant, StudentID: actor, TargetType: "question", FinalGradeID: id, Reason: "fixture"},
		} {
			if _, err := store.CreateAppeal(ctx, tenant, actor, input); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("create with invalid reference: %v", err)
			}
		}
		user := auth.User{TenantID: tenant, ID: actor, Permissions: []string{appealManagePermission}}
		query := "?cursor=" + pagination.Encode(time.Now(), id)
		if status, _ := listAppeals(t, NewHandler(store, nil), user, query); status != http.StatusBadRequest {
			t.Fatalf("invalid cursor status=%d", status)
		}
	}
}

func TestPostgresAppealUUIDCursorKeepsTiesAndAssignmentScope(t *testing.T) {
	f := newAppealSubjectFixture(t)
	f.exec(`CREATE TABLE exam_class (LIKE public.exam_class INCLUDING ALL)`)
	first, second, older := f.appeal("legacy"), f.appeal("legacy"), f.appeal("legacy")
	f.exec(`UPDATE appeal SET assigned_to=$1,created_at='2026-10-01 00:00:00Z'`, f.manager)
	f.exec(`UPDATE appeal SET created_at=created_at-interval '1 minute' WHERE id=$1`, older)
	// 更新的未受派记录不能占用分页名额。相同时间的两条记录按 ID 逆序各出现一次。
	f.exec(`UPDATE appeal SET created_at='2026-10-02 00:00:00Z' WHERE id=$1`, f.appeal("legacy"))
	scope := &auth.AccessScope{TenantID: f.tenant, ActorID: f.manager, AssignedOnly: true}
	filter := ListFilter{AccessScope: scope, Limit: 1}
	store := NewPostgresStore(f.db)
	for _, want := range []string{max(first, second), min(first, second), older} {
		page, err := store.ListAppeals(t.Context(), f.tenant, filter)
		if err != nil || len(page) != 1 || page[0].ID != want {
			t.Fatalf("expected page %s, got %+v, err=%v", want, page, err)
		}
		filter.CursorCreatedAt, filter.CursorID = page[0].CreatedAt, page[0].ID
	}
	if page, err := store.ListAppeals(t.Context(), f.tenant, filter); err != nil || len(page) != 0 {
		t.Fatalf("unexpected final page: %+v err=%v", page, err)
	}
}

func TestPostgresAppealUUIDWorkflowAndEvidence(t *testing.T) {
	f := newAppealSubjectFixture(t)
	ctx := t.Context()
	store := NewPostgresStore(f.db)
	original := f.actor("original", f.school, "active", []string{"mathematics"}, "teacher")
	reviewer := f.actor("independent", f.school, "active", []string{"mathematics"}, "teacher")
	input := seedLegacyQuestionAppeal(t, f, original)
	item, err := store.CreateAppeal(ctx, f.tenant, f.manager, input)
	if err != nil || item.SubmissionGradeID != f.submissionGrade || item.FinalGradeID != input.FinalGradeID {
		t.Fatalf("create appeal: %+v, err=%v", item, err)
	}
	if _, err := store.GetAppeal(ctx, uuid.NewString(), item.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant lookup: %v", err)
	}
	detail, err := store.GetAppeal(ctx, f.tenant, item.ID)
	ev := detail.Evidence
	if err != nil || ev == nil || ev.FinalGrade["id"] != input.FinalGradeID || ev.RawAnswer != "manual answer" ||
		ev.OCRText != "page text" || ev.Rubric["question_id"] != item.QuestionID ||
		len(ev.AIGrades) != 1 || len(ev.HumanGrades) != 1 || ev.HumanGrades[0]["reviewer_id"] != original {
		t.Fatalf("grade evidence: %+v, err=%v", ev, err)
	}

	// 两位教师都有本场资格，原批阅人必须回避。拒绝分派不能改变后续分派所需的版本。
	if err := f.assign("legacy", item.ID, original); !errors.Is(err, ErrForbidden) {
		t.Fatalf("original reviewer: %v", err)
	}
	if err := f.assign("legacy", item.ID, "{"+original+"}"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("noncanonical assignee: %v", err)
	}
	if err := f.assign("legacy", item.ID, reviewer); err != nil {
		t.Fatal(err)
	}
	score := 7.0
	recommend := SubmitRecommendationInput{Recommendation: "adjust_score", RecommendedScore: &score, Reason: "check", ExpectedRevision: 2}
	if _, err := store.SubmitRecommendation(ctx, f.tenant, item.ID, original, recommend); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unassigned recommendation: %v", err)
	}
	if _, err := store.SubmitRecommendation(ctx, f.tenant, item.ID, reviewer, recommend); err != nil {
		t.Fatal(err)
	}

	decision := ReviewAppealInput{Status: "score_adjusted", AdjustedScore: &score, Reason: "adjust", ExpectedRevision: 3}
	decision.FinalGradeID = "{" + item.FinalGradeID + "}"
	if _, _, err := store.ReviewAppeal(ctx, f.tenant, item.ID, f.manager, decision); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("noncanonical final grade: %v", err)
	}
	decision.FinalGradeID = ""
	reviewed, adjustment, err := store.ReviewAppeal(ctx, f.tenant, item.ID, f.manager, decision)
	if err != nil || adjustment == nil || adjustment.Delta != 2 || len(reviewed.Adjustments) != 1 ||
		reviewed.Adjustments[0].ID != adjustment.ID || reviewed.Evidence == nil || reviewed.Evidence.FinalGrade["score"] != score {
		t.Fatalf("reviewed appeal: %+v, adjustment=%+v, err=%v", reviewed, adjustment, err)
	}
	var total float64
	if err := f.db.QueryRowContext(ctx, `SELECT total_score::float8 FROM submission_grade WHERE id=$1`, f.submissionGrade).Scan(&total); err != nil || total != score {
		t.Fatalf("adjusted total=%v, err=%v", total, err)
	}
	closeInput := CloseAppealInput{Reason: "done", ExpectedRevision: 3}
	if _, err := store.CloseAppeal(ctx, f.tenant, item.ID, f.manager, closeInput); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	closeInput.ExpectedRevision = reviewed.Revision
	if closed, err := store.CloseAppeal(ctx, f.tenant, item.ID, f.manager, closeInput); err != nil || closed.Status != "closed" {
		t.Fatalf("close appeal: %+v, err=%v", closed, err)
	}

	f.exec(`INSERT INTO score_release_current(tenant_id,exam_id,release_id) VALUES($1,$2,$3)`, f.tenant, f.exam, uuid.NewString())
	if _, err := store.CreateAppeal(ctx, f.tenant, f.manager, input); !errors.Is(err, ErrVersionedAppealRequired) {
		t.Fatalf("legacy appeal after versioned release: %v", err)
	}
}

func TestPostgresWholeExamAppealKeepsEvidenceOnOwnSubmission(t *testing.T) {
	f := newAppealSubjectFixture(t)
	ctx := t.Context()
	store := NewPostgresStore(f.db)
	input := seedLegacyQuestionAppeal(t, f, f.manager)
	input.TargetType = "exam"
	original := input.FinalGradeID
	var before int
	if err := f.db.QueryRowContext(ctx, `SELECT count(*) FROM appeal WHERE tenant_id=$1`, f.tenant).Scan(&before); err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE final_grade SET submission_id=$2 WHERE id=$1`, original, uuid.NewString())
	if _, err := store.CreateAppeal(ctx, f.tenant, f.manager, input); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unrelated grade accepted: %v", err)
	}
	var after int
	if err := f.db.QueryRowContext(ctx, `SELECT count(*) FROM appeal WHERE tenant_id=$1`, f.tenant).Scan(&after); err != nil || after != before {
		t.Fatalf("rejected appeal changed row count from %d to %d: %v", before, after, err)
	}
	input.FinalGradeID = ""
	created, err := store.CreateAppeal(ctx, f.tenant, f.manager, input)
	if err != nil || created.Evidence != nil || created.FinalGradeID != "" {
		t.Fatalf("whole-exam appeal: %+v err=%v", created, err)
	}
	// 存量记录也须在读证据时核对答卷，不能只靠新增时的校验。
	f.exec(`UPDATE appeal SET final_grade_id=$2 WHERE id=$1`, created.ID, original)
	got, err := store.GetAppeal(ctx, f.tenant, created.ID)
	if !errors.Is(err, ErrNotFound) || got.Evidence != nil {
		t.Fatalf("inconsistent historical row returned evidence: %+v err=%v", got, err)
	}
}

func seedLegacyQuestionAppeal(t *testing.T, f *appealSubjectFixture, original string) CreateAppealInput {
	t.Helper()
	for _, table := range []string{"score_release_current", "answer_segment", "answer_segment_answer", "ocr_result", "ai_grade", "question_rubric"} {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	var student, submission string
	if err := f.db.QueryRowContext(t.Context(), `SELECT student_id::text,submission_id::text FROM submission_grade WHERE id=$1`, f.submissionGrade).Scan(&student, &submission); err != nil {
		t.Fatal(err)
	}
	page, segment, question, final := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	f.exec(`INSERT INTO answer_segment(id,tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status)
VALUES($1,$2,$3,$4,$5,'1','{}','manual','accepted')`, segment, f.tenant, submission, page, question)
	f.exec(`INSERT INTO answer_segment_answer(tenant_id,answer_segment_id,answer_text,source,recorded_by)
VALUES($1,$2,'manual answer','manual_entry',$3)`, f.tenant, segment, f.manager)
	f.exec(`INSERT INTO ocr_result(tenant_id,ocr_task_id,submission_id,submission_page_id,text,bbox,confidence,ocr_engine,ocr_version)
VALUES($1,$2,$3,$4,'page text','{}',0.9,'fixture','v1')`, f.tenant, uuid.NewString(), submission, page)
	f.exec(`INSERT INTO ai_grade(tenant_id,answer_segment_id,question_id,question_no,question_type,answer_version,grader_type,rule_version,
suggested_score,max_score,confidence,needs_human_review,created_by)
VALUES($1,$2,$3,'1','single_choice','v1','rule_based_objective','v1',5,10,0.9,true,$4)`, f.tenant, segment, question, f.manager)
	f.exec(`INSERT INTO question_rubric(tenant_id,question_id,rubric_version_id,status,max_score,created_by)
VALUES($1,$2,$3,'approved',10,$4)`, f.tenant, question, uuid.NewString(), f.manager)
	f.exec(`INSERT INTO human_grade(tenant_id,review_task_id,answer_segment_id,reviewer_id,score,max_score,grade_round)
VALUES($1,$2,$3,$4,5,10,'single')`, f.tenant, uuid.NewString(), segment, original)
	f.exec(`INSERT INTO final_grade(id,tenant_id,exam_id,question_id,question_no,answer_segment_id,submission_id,
anonymous_code,score,max_score,source,status,locked,created_by)
VALUES($1,$2,$3,$4,'1',$5,$6,'synthetic',5,10,'single_review','locked',true,$7)`, final, f.tenant, f.exam, question, segment, submission, original)
	return CreateAppealInput{ExamID: f.exam, StudentID: student, TargetType: "question", FinalGradeID: final, Reason: "fixture"}
}

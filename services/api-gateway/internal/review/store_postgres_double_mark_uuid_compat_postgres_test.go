package review

import (
	"errors"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestPostgresDoubleMarkPolicyUUIDFiltersAndWriteFallback(t *testing.T) {
	f := newSubjectAssignmentFixture(t)
	ctx := t.Context()
	store := NewPostgresStore(f.db)
	// 通用夹具只复制列和默认值。这里恢复考试级策略的唯一约束，才能区分规范更新和旧插入回退。
	f.exec("CREATE UNIQUE INDEX uq_double_mark_policy_exam ON double_mark_policy(tenant_id,exam_id) WHERE question_id IS NULL AND deleted_at IS NULL")
	f.exec("CREATE TABLE exam_class AS TABLE public.exam_class WITH NO DATA")
	const exam = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const question = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	const otherExam = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	for _, examID := range []string{exam, otherExam} {
		f.insert("exam", map[string]any{"id": examID, "tenant_id": f.tenant, "school_id": f.school})
	}
	f.insert("question", map[string]any{"id": question, "tenant_id": f.tenant, "exam_id": exam})
	input := SetDoubleMarkPolicyInput{Enabled: true, Threshold: 1, ResolutionStrategy: "average"}
	original, err := store.SetExamDoubleMarkPolicy(ctx, f.tenant, exam, f.manager, input)
	if err != nil {
		t.Fatal(err)
	}
	input.Threshold = 2
	updated, err := store.SetExamDoubleMarkPolicy(ctx, f.tenant, " "+exam+" ", f.manager, input)
	if err != nil || updated.ID != original.ID || updated.Threshold != 2 {
		t.Fatalf("canonical update=%#v err=%v", updated, err)
	}
	input.Threshold = 3
	_, err = store.SetExamDoubleMarkPolicy(ctx, f.tenant, strings.ToUpper(exam), f.manager, input)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" || pgErr.ConstraintName != "uq_double_mark_policy_exam" {
		t.Fatalf("uppercase existing exam should reach the insert constraint: %v", err)
	}
	fallback, err := store.SetExamDoubleMarkPolicy(ctx, f.tenant, strings.ToUpper(otherExam), f.manager, input)
	if err != nil || fallback.ExamID != otherExam || fallback.QuestionID != "" || fallback.Threshold != 3 {
		t.Fatalf("uppercase new exam insert=%#v err=%v", fallback, err)
	}
	if _, err := store.SetExamDoubleMarkPolicy(ctx, f.tenant, "invalid", f.manager, input); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("invalid exam should fail at the insert: %v", err)
	}
	if _, err := store.SetExamDoubleMarkPolicy(ctx, f.tenant, "", f.manager, input); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty exam=%v", err)
	}
	questionPolicy, err := store.SetQuestionDoubleMarkPolicy(ctx, f.tenant, question, f.manager, input)
	if err != nil {
		t.Fatal(err)
	}
	input.Threshold = 4
	questionUpdate, err := store.SetQuestionDoubleMarkPolicy(ctx, f.tenant, question, f.manager, input)
	if err != nil || questionUpdate.ID != questionPolicy.ID || questionUpdate.Threshold != 4 {
		t.Fatalf("question update=%#v err=%v", questionUpdate, err)
	}
	if _, err := store.SetQuestionDoubleMarkPolicy(ctx, f.tenant, strings.ToUpper(question), f.manager, input); !errors.Is(err, ErrNotFound) {
		t.Fatalf("uppercase question=%v", err)
	}
	scope := auth.AccessScope{TenantID: f.tenant, ActorID: f.manager, ExamIDs: []string{exam, strings.ToUpper(otherExam), "invalid"}}
	access := auth.ExamCollectionAccess{Scope: &scope}
	policies, err := store.ListDoubleMarkPolicies(ctx, f.tenant, PolicyFilter{Access: access})
	if err != nil || len(policies) != 2 || policies[0].ID != original.ID || policies[0].QuestionID != "" || policies[0].Threshold != 2 || policies[1].ID != questionPolicy.ID {
		t.Fatalf("scoped list with empty selectors=%#v err=%v", policies, err)
	}
	policies, err = store.ListDoubleMarkPolicies(ctx, f.tenant, PolicyFilter{ExamID: exam, QuestionID: question, Access: access})
	if err != nil || len(policies) != 1 || policies[0].ID != questionPolicy.ID || policies[0].Threshold != 4 {
		t.Fatalf("combined exam and question filters=%#v err=%v", policies, err)
	}
	for _, filter := range []PolicyFilter{
		{ExamID: otherExam, Access: access},
		{ExamID: strings.ToUpper(exam), Access: access},
		{QuestionID: "{" + question + "}", Access: access},
		{QuestionID: "invalid", Access: access},
	} {
		policies, err := store.ListDoubleMarkPolicies(ctx, f.tenant, filter)
		if err != nil || policies == nil || len(policies) != 0 {
			t.Fatalf("filter=%#v policies=%#v err=%v", filter, policies, err)
		}
	}
	wrongScope := auth.AccessScope{TenantID: uuid.NewString(), ActorID: f.manager}
	if _, err := store.ListDoubleMarkPolicies(ctx, f.tenant, PolicyFilter{ExamID: "invalid", Access: auth.ExamCollectionAccess{Scope: &wrongScope}}); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("collection must validate access before classifying a malformed filter: %v", err)
	}
}

func TestPostgresDoubleMarkUUIDSubmissionAndTaskLabels(t *testing.T) {
	// 对同一题目策略验证阈值两侧和等值。只有分差严格超过阈值才应创建仲裁任务。
	for _, test := range []struct {
		name                   string
		first, second, average float64
		arbitration            bool
	}{
		{"below", 3, 4, 3.5, false},
		{"equal", 3, 5, 4, false},
		{"above", 2, 5, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkDoubleMarkUUIDSubmission(t, test.first, test.second, test.average, test.arbitration)
		})
	}
}

func checkDoubleMarkUUIDSubmission(t *testing.T, firstScore, secondScore, average float64, arbitration bool) {
	t.Helper()
	f := newSubjectAssignmentFixture(t)
	ctx := t.Context()
	store := NewPostgresStore(f.db)
	// 000245 用自增列区分同一答题块的多次定分，隔离测试表也必须保留这一行为。
	f.exec("CREATE TABLE final_grade (LIKE public.final_grade INCLUDING DEFAULTS INCLUDING IDENTITY)")
	f.exec("CREATE TABLE review_draft (LIKE public.review_draft INCLUDING DEFAULTS)")
	f.exec("CREATE TABLE exam_class AS TABLE public.exam_class WITH NO DATA")
	exam, segment := f.segment("math")
	reviewer1 := f.actor("uuid-mark-one", f.school, []string{"mathematics"}, "grader")
	reviewer2 := f.actor("uuid-mark-two", f.school, []string{"数学"}, "grader")
	if _, err := store.SetExamDoubleMarkPolicy(ctx, f.tenant, exam, f.manager, SetDoubleMarkPolicyInput{Enabled: true, Threshold: 0, ResolutionStrategy: "higher"}); err != nil {
		t.Fatal(err)
	}
	var question string
	if err := f.db.QueryRowContext(ctx, "SELECT question_id::text FROM answer_segment WHERE tenant_id=$1::uuid AND id=$2::uuid", f.tenant, segment).Scan(&question); err != nil {
		t.Fatal(err)
	}
	// 题目策略不存在时应读取考试策略，再用后续会话验证题目策略优先。
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	fallback, err := store.effectivePolicyTx(ctx, tx, f.tenant, exam, question)
	_ = tx.Rollback()
	if err != nil || fallback.QuestionID != "" || fallback.ResolutionStrategy != "higher" {
		t.Fatalf("exam fallback=%#v err=%v", fallback, err)
	}
	if _, err := store.SetQuestionDoubleMarkPolicy(ctx, f.tenant, question, f.manager, SetDoubleMarkPolicyInput{Enabled: true, Threshold: 2, ResolutionStrategy: "average"}); err != nil {
		t.Fatal(err)
	}
	session, err := store.CreateDoubleMarkSession(ctx, f.tenant, f.manager, CreateDoubleMarkSessionInput{
		AnswerSegmentID: segment, FirstReviewerID: reviewer1, SecondReviewerID: reviewer2,
	})
	if err != nil || session.Threshold != 2 || session.ResolutionStrategy != "average" {
		t.Fatalf("question override session=%#v err=%v", session, err)
	}
	if _, err := store.GetDoubleMarkSession(ctx, f.tenant, "{"+session.ID+"}"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("braced session lookup=%v", err)
	}
	sessions, err := store.ListDoubleMarkSessions(ctx, f.tenant, DoubleMarkSessionFilter{
		Status: "pending", ExamID: exam, QuestionID: question, AnswerSegmentID: segment,
		Access: auth.ExamCollectionAccess{Scope: &auth.AccessScope{TenantID: f.tenant, ActorID: f.manager, ExamIDs: []string{exam}}},
	})
	if err != nil || len(sessions) != 1 || sessions[0].ID != session.ID {
		t.Fatalf("sessions=%#v err=%v", sessions, err)
	}
	sessions, err = store.ListDoubleMarkSessions(ctx, f.tenant, DoubleMarkSessionFilter{})
	if err != nil || len(sessions) != 1 || sessions[0].ID != session.ID {
		t.Fatalf("session list with empty selectors=%#v err=%v", sessions, err)
	}
	for _, filter := range []DoubleMarkSessionFilter{{ExamID: "{" + exam + "}"}, {QuestionID: "{" + question + "}"}, {AnswerSegmentID: "invalid"}} {
		sessions, err = store.ListDoubleMarkSessions(ctx, f.tenant, filter)
		if err != nil || sessions == nil || len(sessions) != 0 {
			t.Fatalf("filter=%#v sessions=%#v err=%v", filter, sessions, err)
		}
	}
	tasks, err := store.ListTasks(ctx, f.tenant, ListFilter{ExamID: exam})
	if err != nil || len(tasks) != 2 {
		t.Fatalf("exam tasks=%#v err=%v", tasks, err)
	}
	for _, task := range tasks {
		if task.ExamName != "synthetic math" || task.Subject != "math" {
			t.Fatalf("existing task lost exam labels: %#v", task)
		}
	}
	foreignExam := uuid.NewString()
	f.insert("exam", map[string]any{"id": foreignExam, "tenant_id": uuid.NewString(), "name": "foreign exam"})
	labels := []ReviewTask{{ExamID: foreignExam}, {ExamID: "{" + exam + "}"}, {ExamID: exam}, {ExamID: ""}}
	if err := store.hydrateTaskDisplayLabels(ctx, f.tenant, labels); err != nil || labels[0].ExamName != "" || labels[1].ExamName != "" || labels[2].ExamName != "synthetic math" || labels[3].ExamName != "" {
		t.Fatalf("task label array=%#v err=%v", labels, err)
	}
	run := uuid.NewString()
	f.insert("scoring_run", map[string]any{"id": run, "tenant_id": f.tenant, "exam_id": exam, "status": "cancelled", "total_count": 1, "review_count": 1})
	f.exec("UPDATE review_task SET scoring_run_id=$1::uuid WHERE tenant_id=$2::uuid AND id IN ($3::uuid,$4::uuid)", run, f.tenant, session.FirstReviewTaskID, session.SecondReviewTaskID)
	input := SubmitGradeInput{ExpectedRevision: 1, Score: firstScore, ScoreOnly: true}
	// 同一个任务先拒绝旧条件不匹配的编号和已取消的父运行；恢复运行后原版本仍可提交。
	if _, err := store.SubmitGrade(ctx, f.tenant, "{"+session.FirstReviewTaskID+"}", reviewer1, input); !errors.Is(err, ErrNotFound) {
		t.Fatalf("braced task submission=%v", err)
	}
	if _, err := store.SubmitGrade(ctx, f.tenant, session.FirstReviewTaskID, reviewer1, input); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("cancelled parent accepted submission: %v", err)
	}
	f.exec("UPDATE scoring_run SET status='needs_review' WHERE tenant_id=$1::uuid AND id=$2::uuid", f.tenant, run)
	if _, err := store.SubmitGrade(ctx, f.tenant, session.FirstReviewTaskID, reviewer2, input); !errors.Is(err, ErrForbidden) {
		t.Fatalf("different reviewer submitted the first task: %v", err)
	}
	first, err := store.SubmitGrade(ctx, f.tenant, session.FirstReviewTaskID, reviewer1, input)
	if err != nil || first.Task.Status != "submitted" || first.DoubleMarkSession == nil || first.DoubleMarkSession.Status != "first_submitted" || first.FinalGrade != nil {
		t.Fatalf("first mark=%#v err=%v", first, err)
	}
	input.Score = secondScore
	second, err := store.SubmitGrade(ctx, f.tenant, session.SecondReviewTaskID, reviewer2, input)
	if arbitration {
		if err != nil || second.DoubleMarkSession == nil || second.DoubleMarkSession.Status != "needs_arbitration" ||
			second.ArbitrationTask == nil || second.FinalGrade != nil || second.QuestionGradeID != "" {
			t.Fatalf("over-threshold marks must enter arbitration without a grade: %#v err=%v", second, err)
		}
		stored, err := store.GetDoubleMarkSession(ctx, f.tenant, session.ID)
		if err != nil || stored.ArbitrationTaskID != second.ArbitrationTask.ID || stored.FinalGradeID != "" || stored.ScoreDifference == nil || *stored.ScoreDifference != secondScore-firstScore {
			t.Fatalf("wrong arbitration link or difference: %#v err=%v", stored, err)
		}
		var arbitrations, finals, current int
		if err := f.db.QueryRowContext(ctx, `
SELECT (SELECT count(*) FROM arbitration_task WHERE tenant_id=$1 AND answer_segment_id=$2),
       (SELECT count(*) FROM final_grade WHERE tenant_id=$1 AND answer_segment_id=$2),
       (SELECT count(*) FROM question_grade WHERE tenant_id=$1 AND answer_segment_id=$2 AND is_current)`, f.tenant, segment).Scan(&arbitrations, &finals, &current); err != nil || arbitrations != 1 || finals != 0 || current != 0 {
			t.Fatalf("arbitrations=%d finals=%d current=%d err=%v", arbitrations, finals, current, err)
		}
		return
	}
	if err != nil || second.Task.Status != "completed" || second.DoubleMarkSession == nil || second.DoubleMarkSession.Status != "auto_finalized" ||
		second.FinalGrade == nil || second.FinalGrade.Score != average || second.ArbitrationTask != nil || second.QuestionGradeID == "" {
		t.Fatalf("second mark=%#v err=%v", second, err)
	}
	stored, err := store.GetDoubleMarkSession(ctx, f.tenant, session.ID)
	if err != nil || stored.FinalGradeID != second.FinalGrade.ID || stored.ScoreDifference == nil || *stored.ScoreDifference != secondScore-firstScore {
		t.Fatalf("persisted session=%#v err=%v", stored, err)
	}
	var current, linked int
	if err := f.db.QueryRowContext(ctx, `
SELECT count(*), count(*) FILTER (WHERE q.id=$3 AND q.score=$4 AND g.score=$4 AND g.grade_sequence>0)
FROM question_grade q
LEFT JOIN final_grade g ON g.tenant_id=q.tenant_id AND g.answer_segment_id=q.answer_segment_id
  AND g.id=$5 AND g.double_mark_session_id=$6 AND q.evidence->>'final_grade_id'=g.id::text
WHERE q.tenant_id=$1 AND q.answer_segment_id=$2 AND q.is_current`,
		f.tenant, segment, second.QuestionGradeID, average, stored.FinalGradeID, session.ID).Scan(&current, &linked); err != nil || current != 1 || linked != 1 {
		t.Fatalf("current grades=%d linked to expected final=%d err=%v", current, linked, err)
	}
	other, err := store.GetTask(ctx, f.tenant, session.FirstReviewTaskID)
	if err != nil || other.Status != "completed" || other.Revision != 3 {
		t.Fatalf("first task did not complete alongside second: %#v err=%v", other, err)
	}
}

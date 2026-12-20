package appeal

import (
	"errors"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"github.com/google/uuid"
)

func TestPostgresAppealUUIDFiltersKeepCurrentScopeAndStatistics(t *testing.T) {
	f := newAppealSubjectFixture(t)
	ctx := t.Context()
	f.exec(`CREATE TABLE exam_class (LIKE public.exam_class INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING INDEXES)`)
	class, otherSchool, otherExam, otherGrade := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	f.exec(`INSERT INTO exam_class(tenant_id,exam_id,class_id) VALUES($1,$2,$3)`, f.tenant, f.exam, class)
	f.exec(`INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES($1,$2,$3,'Other school exam','math','quiz',10,'grading','ai_assisted','manual_after_confirmation',$4)`, otherExam, f.tenant, otherSchool, f.manager)
	f.exec(`INSERT INTO submission_grade(id,tenant_id,exam_id,submission_id,student_id,anonymous_code,total_score,max_score,status,locked,created_by)
VALUES($1,$2,$3,$4,$5,'other',5,10,'published',true,$6)`, otherGrade, f.tenant, otherExam, uuid.NewString(), uuid.NewString(), f.manager)

	legacy, hidden := f.appeal("legacy"), f.appeal("legacy")
	published, hiddenPublished := f.appeal("published-question"), f.appeal("published-question")
	assignee, student := uuid.NewString(), uuid.NewString()
	f.exec(`UPDATE appeal SET assigned_to=$2,student_id=$3,status='under_review',reviewed_at=created_at+interval '2 hours' WHERE id=$1`, legacy, assignee, student)
	f.exec(`UPDATE appeal SET exam_id=$2,submission_grade_id=$3,assigned_to=$4,status='under_review',
 reviewed_at=created_at+interval '100 hours' WHERE id=$1`, hidden, otherExam, otherGrade, assignee)
	f.exec(`UPDATE question_appeal SET assigned_to=$2,student_id=$3 WHERE id=$1`, published, assignee, student)
	f.exec(`UPDATE question_appeal SET exam_id=$2 WHERE id=$1`, hiddenPublished, otherExam)
	f.exec(`INSERT INTO score_adjustment(tenant_id,appeal_id,exam_id,submission_id,submission_grade_id,
  final_grade_id,question_id,question_no,previous_score,adjusted_score,delta,reason,adjusted_by)
SELECT tenant_id,id,exam_id,submission_id,submission_grade_id,$3,$4,'1',4,5,1,'Synthetic adjustment',$5
FROM appeal WHERE id IN ($1,$2)`, legacy, hidden, uuid.NewString(), uuid.NewString(), f.manager)

	oldStore := NewPostgresStore(f.db)
	newStore := NewPublishedQuestionAppealPostgresStore(f.db)
	scope := &auth.AccessScope{TenantID: f.tenant, ActorID: f.manager, ClassIDs: []string{class}}
	access := auth.ExamCollectionAccess{Scope: scope}
	checkLegacy := func(filter ListFilter, want string) {
		t.Helper()
		rows, err := oldStore.ListAppeals(ctx, f.tenant, filter)
		if err != nil || rows == nil || (want == "" && len(rows) != 0) ||
			(want != "" && (len(rows) != 1 || rows[0].ID != want)) {
			t.Fatalf("legacy appeal selection=%+v error=%v want=%q", rows, err, want)
		}
	}
	checkPublished := func(filter QuestionAppealFilter, want string) {
		t.Helper()
		rows, err := newStore.ListPublishedQuestionAppeals(ctx, f.tenant, filter)
		if err != nil || rows == nil || (want == "" && len(rows) != 0) ||
			(want != "" && (len(rows) != 1 || rows[0].ID != want)) {
			t.Fatalf("published appeal selection=%+v error=%v want=%q", rows, err, want)
		}
	}
	checkLegacy(ListFilter{AccessScope: scope, ExamID: f.exam, StudentID: student, AssignedTo: assignee}, legacy)
	checkLegacy(ListFilter{AccessScope: scope}, legacy)
	checkLegacy(ListFilter{AccessScope: scope, ExamID: otherExam}, "")
	checkPublished(QuestionAppealFilter{Access: access, ExamID: f.exam, StudentID: student, AssignedTo: assignee}, published)
	checkPublished(QuestionAppealFilter{Access: access}, published)
	checkPublished(QuestionAppealFilter{Access: access, ExamID: otherExam}, "")

	// PostgreSQL 可转换带大括号的 UUID。旧的文本语义要求这些请求与授权值都保持零匹配。
	invalidAssignee := "{" + assignee + "}"
	checkLegacy(ListFilter{AccessScope: scope, AssignedTo: invalidAssignee}, "")
	checkPublished(QuestionAppealFilter{Access: access, AssignedTo: invalidAssignee}, "")
	invalidScope := &auth.AccessScope{TenantID: f.tenant, ActorID: invalidAssignee, AssignedOnly: true,
		ExamIDs: []string{"{" + f.exam + "}"}, ClassIDs: []string{"{" + class + "}"}, StudentID: "{" + student + "}"}
	checkLegacy(ListFilter{AccessScope: invalidScope}, "")
	if _, err := newStore.GetPublishedQuestionAppeal(ctx, f.tenant, "{"+published+"}"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("noncanonical published appeal read: %v", err)
	}
	if _, err := newStore.GetPublishedQuestionAppeal(ctx, uuid.NewString(), published); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign published appeal read: %v", err)
	}
	if item, err := newStore.GetPublishedQuestionAppeal(ctx, f.tenant, published); err != nil || item.ID != published {
		t.Fatalf("canonical published appeal read: %+v %v", item, err)
	}

	statistics, err := oldStore.Statistics(ctx, f.tenant, StatisticsFilter{AccessScope: scope, ExamID: f.exam})
	if err != nil || statistics.Total != 1 || statistics.ByStatus["under_review"] != 1 ||
		statistics.ScoreAdjustedCount != 1 || statistics.AverageHandleHours != 2 {
		t.Fatalf("scoped statistics=%+v error=%v", statistics, err)
	}
	mixed, err := auth.ResolveDeclaredAccessScope(auth.User{ID: assignee, TenantID: f.tenant,
		Roles: []string{"school_admin", "arbitrator"}, DataScope: map[string]any{
			"school_admin": map[string]any{"scope": "school", "school_id": f.school},
			"arbitrator":   map[string]any{"scope": "exam_task"},
		},
	})
	if err != nil || !mixed.RestrictsToManagedSchools() || !mixed.AssignedOnly {
		t.Fatalf("mixed role scope=%+v error=%v", mixed, err)
	}
	checkLegacy(ListFilter{AccessScope: &mixed, Limit: 1}, legacy)
	checkLegacy(ListFilter{AccessScope: &mixed, ExamID: otherExam}, "")
	scoped, err := oldStore.Statistics(ctx, f.tenant, StatisticsFilter{AccessScope: &mixed})
	if err != nil || scoped.Total != 1 || scoped.ByStatus["under_review"] != 1 ||
		scoped.ScoreAdjustedCount != 1 || scoped.AverageHandleHours != 2 {
		t.Fatalf("historic foreign assignment affected school statistics=%+v error=%v", scoped, err)
	}
	assignedOnly := &auth.AccessScope{TenantID: f.tenant, ActorID: assignee, AssignedOnly: true}
	checkLegacy(ListFilter{AccessScope: assignedOnly, ExamID: otherExam}, hidden)
	invalidExam := "{" + f.exam + "}"
	empty, err := oldStore.Statistics(ctx, f.tenant, StatisticsFilter{AccessScope: scope, ExamID: invalidExam})
	if err != nil || empty.Total != 0 || empty.ScoreAdjustedCount != 0 || empty.AverageHandleHours != 0 ||
		empty.ByStatus == nil || len(empty.ByStatus) != 0 {
		t.Fatalf("invalid-filter statistics=%+v error=%v", empty, err)
	}
	foreign := &auth.AccessScope{TenantID: uuid.NewString(), ActorID: assignee, TenantWide: true}
	if _, err := oldStore.ListAppeals(ctx, f.tenant, ListFilter{AccessScope: foreign, ExamID: invalidExam}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("legacy list accepted another tenant scope: %v", err)
	}
	if _, err := newStore.ListPublishedQuestionAppeals(ctx, f.tenant, QuestionAppealFilter{
		Access: auth.ExamCollectionAccess{Scope: foreign}, ExamID: invalidExam,
	}); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("published list accepted another tenant scope: %v", err)
	}
}

package review

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestPostgresSchoolAdministratorPersonalStatisticsExcludeForeignHistory(t *testing.T) {
	f := newSubjectAssignmentFixture(t)
	store := NewPostgresStore(f.db)
	actor := uuid.NewString()
	for _, foreign := range []bool{false, true} {
		examID, segmentID := f.segment("math")
		if foreign {
			f.exec(`UPDATE exam SET school_id=$1 WHERE id=$2`, uuid.NewString(), examID)
		}
		var question, submission string
		if err := f.db.QueryRowContext(t.Context(), `SELECT question_id::text,submission_id::text FROM answer_segment WHERE id=$1`, segmentID).Scan(&question, &submission); err != nil {
			t.Fatal(err)
		}
		task := uuid.NewString()
		// 模拟收紧学校边界前留下的外校本人正式评分；历史事实保留，但不能重新扩大管理员读取范围。
		f.insert("review_task", map[string]any{"id": task, "tenant_id": f.tenant, "exam_id": examID, "question_id": question, "question_no": "Q1", "answer_segment_id": segmentID, "submission_id": submission, "assigned_to": actor, "status": "completed"})
		f.insert("human_grade", map[string]any{"id": uuid.NewString(), "tenant_id": f.tenant, "review_task_id": task, "reviewer_id": actor, "score": 2.25, "max_score": 5})
		filter := ListFilter{ExamID: examID, AssignedTo: actor, ScopeActorID: actor, ScopeMode: "school", ScopeSchoolIDs: []string{f.school}, ScopeExamIDs: []string{examID}}
		statistics, err := store.reviewStatistics(t.Context(), f.tenant, filter)
		want := 1
		if foreign {
			want = 0
		}
		if err != nil || statistics == nil || statistics.GradedCount != want {
			t.Fatalf("foreign=%v statistics=%#v err=%v", foreign, statistics, err)
		}
		filter.ScopeMode = "assigned"
		statistics, err = store.reviewStatistics(t.Context(), f.tenant, filter)
		if err != nil || statistics == nil || statistics.GradedCount != 1 {
			t.Fatalf("ordinary assigned teacher lost personal statistics: %#v %v", statistics, err)
		}
	}
}

func TestPostgresReviewStatisticsKeepsUUIDMatchingAndScope(t *testing.T) {
	f := newSubjectAssignmentFixture(t)
	store := NewPostgresStore(f.db)
	const (
		examID     = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		questionID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		schoolID   = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
		actorID    = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	)
	segmentID, submissionID, taskID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	otherActor, otherTask := uuid.NewString(), uuid.NewString()
	f.insert("exam", map[string]any{"id": examID, "tenant_id": f.tenant, "school_id": schoolID, "subject": "math", "name": "synthetic math"})
	f.insert("question", map[string]any{"id": questionID, "tenant_id": f.tenant, "exam_id": examID, "question_no": "Q1", "question_type": "short_answer", "score": 5, "status": "active"})
	f.insert("question_grade", map[string]any{"tenant_id": f.tenant, "exam_id": examID, "question_id": questionID, "answer_segment_id": segmentID, "submission_id": submissionID, "status": "confirmed", "is_current": true, "score": 4, "max_score": 5, "source": "human", "confirmed_by": actorID})
	for id, assignee := range map[string]string{taskID: actorID, otherTask: otherActor} {
		f.insert("review_task", map[string]any{"id": id, "tenant_id": f.tenant, "exam_id": examID, "question_id": questionID, "question_no": "Q1", "answer_segment_id": segmentID, "submission_id": submissionID, "assigned_to": assignee, "status": "completed"})
	}
	// 两份更晚的意见分别来自另一教师和另一分配。本人统计必须同时满足意见与任务的归属。
	f.insert("human_grade", map[string]any{"tenant_id": f.tenant, "review_task_id": taskID, "reviewer_id": actorID, "score": 2.25, "max_score": 5, "created_at": "2026-11-20T00:00:00Z"})
	f.insert("human_grade", map[string]any{"tenant_id": f.tenant, "review_task_id": taskID, "reviewer_id": otherActor, "score": 1, "max_score": 5, "created_at": "2026-11-21T00:00:00Z"})
	f.insert("human_grade", map[string]any{"tenant_id": f.tenant, "review_task_id": otherTask, "reviewer_id": actorID, "score": 3, "max_score": 5, "created_at": "2026-11-21T00:00:00Z"})

	check := func(t *testing.T, tenantID string, filter ListFilter, want int) {
		t.Helper()
		statistics, err := store.reviewStatistics(t.Context(), tenantID, filter)
		if err != nil || statistics == nil || statistics.ExamID != filter.ExamID || statistics.GradedCount != want || len(statistics.Questions) != want {
			t.Fatalf("statistics=%#v err=%v, want %d samples", statistics, err, want)
		}
		if want == 0 {
			if statistics.CorrectRate != nil || statistics.AverageScoreRate != nil {
				t.Fatalf("empty statistics include rates: %#v", statistics)
			}
			return
		}
		wantScope, wantScore := "exam", 4.0
		if filter.AssignedTo != "" {
			wantScope, wantScore = "personal", 2.25
		}
		question := statistics.Questions[0]
		if statistics.Scope != wantScope || question.QuestionID != questionID || question.AverageScore == nil || *question.AverageScore != wantScore {
			t.Fatalf("statistics=%#v, want scope %q and score %g", statistics, wantScope, wantScore)
		}
	}

	t.Run("exam and question selectors", func(t *testing.T) {
		base := ListFilter{ExamID: examID, QuestionID: questionID}
		check(t, f.tenant, base, 1)
		check(t, f.tenant, ListFilter{ExamID: examID}, 1)
		check(t, f.tenant, ListFilter{ExamID: examID, AssignedTo: actorID}, 1)
		check(t, f.tenant, ListFilter{}, 0)
		check(t, uuid.NewString(), base, 0)
		for _, variant := range []struct {
			name   string
			format func(string) string
		}{
			{"invalid", func(string) string { return "invalid" }},
			{"uppercase", strings.ToUpper},
			{"braced", func(id string) string { return "{" + id + "}" }},
		} {
			t.Run(variant.name, func(t *testing.T) {
				check(t, f.tenant, ListFilter{ExamID: variant.format(examID)}, 0)
				check(t, f.tenant, ListFilter{ExamID: examID, QuestionID: variant.format(questionID)}, 0)
				check(t, f.tenant, ListFilter{ExamID: examID, QuestionID: variant.format(questionID), AssignedTo: actorID}, 0)
			})
		}
	})

	t.Run("school and class permissions", func(t *testing.T) {
		for _, tc := range []struct {
			name, mode     string
			schools, exams []string
			want           int
		}{
			{"school exact", "school", []string{schoolID}, nil, 1},
			{"school variants", "school", []string{"invalid", strings.ToUpper(schoolID), "{" + schoolID + "}"}, []string{examID}, 0},
			{"school comma list", "school", []string{"invalid," + schoolID}, nil, 1},
			{"class exact", "class", nil, []string{examID, "invalid"}, 1},
			{"class variants", "class", []string{schoolID}, []string{strings.ToUpper(examID), "{" + examID + "}"}, 0},
			{"class empty", "class", []string{schoolID}, nil, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				check(t, f.tenant, ListFilter{ExamID: examID, ScopeMode: tc.mode, ScopeSchoolIDs: tc.schools, ScopeExamIDs: tc.exams}, tc.want)
			})
		}
	})

	t.Run("assigned reviewer identity", func(t *testing.T) {
		for _, tc := range []struct {
			name, assignee, actor string
			want                  int
		}{
			{"exact", actorID, actorID, 1},
			{"different actors", actorID, otherActor, 0},
			{"uppercase actor", actorID, strings.ToUpper(actorID), 0},
			{"braced assignee", "{" + actorID + "}", actorID, 0},
			{"same uppercase", strings.ToUpper(actorID), strings.ToUpper(actorID), 0},
			{"same invalid", "invalid", "invalid", 0},
			{"empty", "", "", 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				check(t, f.tenant, ListFilter{ExamID: examID, QuestionID: questionID, ScopeMode: "assigned", AssignedTo: tc.assignee, ScopeActorID: tc.actor}, tc.want)
			})
		}
	})

	aggregate, err := store.AggregateTasks(t.Context(), f.tenant, ListFilter{ExamID: examID, QuestionID: questionID, IncludeStatistics: true, ScopeMode: "school", ScopeSchoolIDs: []string{schoolID}})
	if err != nil || aggregate.Statistics == nil || aggregate.Statistics.GradedCount != 1 || aggregate.Statistics.Scope != "exam" {
		t.Fatalf("aggregate=%#v err=%v", aggregate, err)
	}
}

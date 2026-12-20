package review

import (
	"database/sql/driver"
	"errors"
	"testing"
	"time"
)

func TestPostgresArbitrationPolicyReadFailureRollsBack(t *testing.T) {
	const (
		sessionID    = "ca0677ca-4448-4421-9391-34ee439a845a"
		secondTaskID = "ef64251d-31dc-4b4a-b99f-e266c210ba08"
	)
	policyErr := errors.New("double mark policy query failed")
	now := time.Unix(0, 0).UTC()
	firstGrade := []driver.Value{"first-grade", "tenant", "first-task", reviewBatch34SegmentID, "first-reviewer", float64(5), float64(10.5), []byte(`[]`), "", "", "", "", "first_mark", "", now}
	secondGrade := []driver.Value{"second-grade", "tenant", secondTaskID, reviewBatch34SegmentID, "second-reviewer", float64(2), float64(10.5), []byte(`null`), "", "", "", "", "second_mark", "", now}
	resolutionSteps := func(target string) []reviewBatch34Step {
		return []reviewBatch34Step{
			{name: "session lock", fragment: "FROM double_mark_session", lock: true, columns: 21, args: []any{"tenant", target}, rows: [][]driver.Value{{
				sessionID, "tenant", "exam", "question", "Q1", reviewBatch34SegmentID, "submission", "anonymous", "first-task", secondTaskID, "first-reviewer", "second-reviewer",
				float64(1), "average", "first_submitted", nil, "", "", "actor", now, now,
			}}},
			{name: "first grade", fragment: "FROM human_grade", columns: 15, args: []any{"tenant", "first-task"}, rows: [][]driver.Value{firstGrade}},
			{name: "second grade", fragment: "FROM human_grade", columns: 15, args: []any{"tenant", secondTaskID}, rows: [][]driver.Value{secondGrade}},
			{name: "policy read fails", fragment: "FROM double_mark_policy", args: []any{"tenant", "exam", "question"}, err: policyErr},
		}
	}

	t.Run("manager creates arbitration", func(t *testing.T) {
		steps := []reviewBatch34Step{
			{name: "optional parent run", fragment: "SELECT rt.scoring_run_id::text", columns: 1, args: []any{"tenant", sessionID}, rows: [][]driver.Value{{nil}}},
		}
		store, script := openReviewBatch34Store(t, append(steps, resolutionSteps(sessionID)...))
		result, err := store.CreateArbitrationTask(t.Context(), "tenant", "actor", CreateArbitrationTaskInput{DoubleMarkSessionID: sessionID})
		if !errors.Is(err, policyErr) || result.ID != "" {
			t.Fatalf("arbitration=%#v err=%v", result, err)
		}
		assertReviewBatch34Script(t, script)
	})

	t.Run("second grade triggers arbitration", func(t *testing.T) {
		taskRow := func(status string, revision int64) []driver.Value {
			return []driver.Value{secondTaskID, "tenant", "exam", "question", "Q1", reviewBatch34SegmentID, "submission", "anonymous", "double_mark_required",
				status, int64(0), "second-reviewer", "", "second_mark", nil, revision, "actor", now, now, ""}
		}
		steps := []reviewBatch34Step{
			{name: "optional parent run", fragment: "SELECT scoring_run_id::text", columns: 1, args: []any{"tenant", secondTaskID}, rows: [][]driver.Value{{nil}}},
			{name: "task lock", fragment: "FROM review_task", lock: true, columns: 20, args: []any{"tenant", secondTaskID}, rows: [][]driver.Value{taskRow("assigned", 1)}},
		}
		steps = append(steps, reviewBatch34ContextSteps()...)
		// 策略读取发生在写入第二份成绩、更新任务和清理草稿之后。脚本要求整笔事务回滚，且没有仲裁写入。
		steps = append(steps,
			reviewBatch34Step{name: "write second grade", fragment: "INSERT INTO human_grade", columns: 15,
				args: []any{"tenant", secondTaskID, reviewBatch34SegmentID, "second-reviewer", float64(2), float64(10.5), []byte(`null`), "", "", "", "", "second_mark", ""},
				rows: [][]driver.Value{secondGrade}},
			reviewBatch34Step{name: "submit task", fragment: "UPDATE review_task", columns: 20,
				args: []any{"tenant", secondTaskID, "", int64(1)}, rows: [][]driver.Value{taskRow("submitted", 2)}},
			reviewBatch34Step{name: "clear draft", kind: "exec", fragment: "UPDATE review_draft", args: []any{"tenant", secondTaskID, "second-reviewer"}},
		)
		store, script := openReviewBatch34Store(t, append(steps, resolutionSteps(secondTaskID)...))
		result, err := store.SubmitGrade(t.Context(), "tenant", secondTaskID, "second-reviewer", SubmitGradeInput{Score: 2, ScoreOnly: true, ExpectedRevision: 1})
		if !errors.Is(err, policyErr) || result.Grade.ID != "" || result.ArbitrationTask != nil {
			t.Fatalf("submission=%#v err=%v", result, err)
		}
		assertReviewBatch34Script(t, script)
	})
}

func TestPostgresArbitrationDefaultsToRecusalWhenPolicyIsAbsent(t *testing.T) {
	store, script := openReviewBatch34Store(t, []reviewBatch34Step{
		{name: "question policy absent", fragment: "question_id = $3::uuid", args: []any{"tenant", "exam", "question"}},
		{name: "exam policy absent", fragment: "question_id IS NULL", args: []any{"tenant", "exam"}},
		{name: "exam has no default policy", fragment: "SELECT grading_mode", columns: 1, args: []any{"tenant", "exam"}, rows: [][]driver.Value{{"manual"}}},
	})
	ctx := t.Context()
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	allowed, err := store.arbitrationAllowsSameReviewerTx(ctx, tx, "tenant", reviewBatch34Session())
	_ = tx.Rollback()
	if err != nil || allowed {
		t.Fatalf("allow same reviewer=%t err=%v", allowed, err)
	}
	assertReviewBatch34Script(t, script)
}

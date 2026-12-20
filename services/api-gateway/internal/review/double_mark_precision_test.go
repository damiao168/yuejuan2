package review

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"
	"time"
)

func TestDoubleMarkRoutesAtHundredthPointThreshold(t *testing.T) {
	for _, tt := range []struct {
		name       string
		second     float64
		difference float64
		status     string
	}{
		{name: "below", second: 1.09, difference: 0.09, status: "auto_finalized"},
		{name: "equal", second: 1.1, difference: 0.1, status: "auto_finalized"},
		{name: "above", second: 1.11, difference: 0.11, status: "needs_arbitration"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			store := NewMemoryStore()
			store.AddContext(tenantID, "segment-1", reviewContext())
			if _, err := store.SetExamDoubleMarkPolicy(ctx, tenantID, "exam-1", "manager-1", SetDoubleMarkPolicyInput{
				Enabled: true, Threshold: 0.1, ResolutionStrategy: "second",
			}); err != nil {
				t.Fatal(err)
			}
			session, err := store.CreateDoubleMarkSession(ctx, tenantID, "manager-1", CreateDoubleMarkSessionInput{
				AnswerSegmentID: "segment-1", FirstReviewerID: "reviewer-1", SecondReviewerID: "reviewer-2",
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.SubmitGrade(ctx, tenantID, session.FirstReviewTaskID, "reviewer-1", SubmitGradeInput{
				ExpectedRevision: 1, Score: 1, ScoreOnly: true,
			}); err != nil {
				t.Fatal(err)
			}
			result, err := store.SubmitGrade(ctx, tenantID, session.SecondReviewTaskID, "reviewer-2", SubmitGradeInput{
				ExpectedRevision: 1, Score: tt.second, ScoreOnly: true,
			})
			if err != nil || result.DoubleMarkSession == nil {
				t.Fatalf("second submission session=%#v, err=%v", result.DoubleMarkSession, err)
			}
			resolved := result.DoubleMarkSession
			if resolved.Status != tt.status || resolved.ScoreDifference == nil || *resolved.ScoreDifference != tt.difference {
				t.Fatalf("resolution=%#v, want status=%s difference=%v", resolved, tt.status, tt.difference)
			}
			if tt.status == "needs_arbitration" {
				if result.FinalGrade != nil || result.ArbitrationTask == nil || result.ArbitrationTask.ScoreDifference != tt.difference {
					t.Fatalf("arbitration result=%#v", result)
				}
				return
			}
			if result.ArbitrationTask != nil || result.FinalGrade == nil || result.FinalGrade.Score != tt.second {
				t.Fatalf("automatic final grade result=%#v", result)
			}
			_, err = store.CreateArbitrationTask(ctx, tenantID, "manager-1", CreateArbitrationTaskInput{DoubleMarkSessionID: session.ID})
			if !errors.Is(err, ErrInvalidTransition) {
				t.Fatalf("manual arbitration within threshold returned %v", err)
			}
		})
	}
}

func TestPostgresDoubleMarkFinalizesAtHundredthPointThreshold(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(0, 0).UTC()
	// SQL 驱动返回 NUMERIC(8,2) 转成 float8 后的分数。1.1 减 1 的浮点结果略大于 0.1。
	steps := []reviewBatch34Step{
		{name: "session lock", fragment: "FROM double_mark_session", lock: true, columns: 21, args: []any{"tenant", "second-task"}, rows: [][]driver.Value{{
			"session", "tenant", "exam", "question", "Q1", reviewBatch34SegmentID, "submission", "anonymous", "first-task", "second-task", "first-reviewer", "second-reviewer",
			float64(0.1), "second", "first_submitted", nil, "", "", "actor", now, now,
		}}},
		{name: "first grade", fragment: "FROM human_grade", columns: 15, args: []any{"tenant", "first-task"}, rows: [][]driver.Value{{
			"first-grade", "tenant", "first-task", reviewBatch34SegmentID, "first-reviewer", float64(1), float64(10.5), []byte(`[]`), "", "", "", "", "first_mark", "", now,
		}}},
		{name: "second grade", fragment: "FROM human_grade", columns: 15, args: []any{"tenant", "second-task"}, rows: [][]driver.Value{{
			"second-grade", "tenant", "second-task", reviewBatch34SegmentID, "second-reviewer", float64(1.1), float64(10.5), []byte(`[]`), "", "", "", "", "second_mark", "", now,
		}}},
	}
	steps = append(steps, reviewBatch34ContextSteps()...)
	steps = append(steps,
		reviewBatch34Step{name: "final grade", fragment: "INSERT INTO final_grade", columns: 18,
			args: []any{"tenant", "exam", "question", "Q1", reviewBatch34SegmentID, "submission", "anonymous", float64(1.1), float64(10.5), "double_mark_auto", "session", "", "second", "actor"},
			rows: [][]driver.Value{{"final", "tenant", "exam", "question", "Q1", reviewBatch34SegmentID, "submission", "anonymous", float64(1.1), float64(10.5), "double_mark_auto", "session", "", "second", false, "actor", now, now}}},
		reviewBatch34Step{name: "session difference", kind: "exec", fragment: "SET status = 'auto_finalized'", args: []any{"tenant", "session", float64(0.1), "final"}},
		reviewBatch34Step{name: "complete both tasks", kind: "exec", fragment: "UPDATE review_task", args: []any{"tenant", "first-task", "second-task"}},
	)
	store, script := openReviewBatch34Store(t, steps)
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	session, final, arbitration, err := store.resolveDoubleMarkAfterGradeTx(ctx, tx, "tenant", "actor", ReviewTask{ID: "second-task"})
	_ = tx.Rollback()
	if err != nil || final == nil || final.Score != 1.1 || arbitration != nil || session == nil || session.Status != "auto_finalized" || session.ScoreDifference == nil || *session.ScoreDifference != 0.1 {
		t.Fatalf("resolution session=%#v final=%#v arbitration=%#v err=%v", session, final, arbitration, err)
	}
	assertReviewBatch34Script(t, script)
}

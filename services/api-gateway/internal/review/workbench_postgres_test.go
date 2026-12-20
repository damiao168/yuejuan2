package review

import (
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
)

func TestPostgresClaimNextTaskBindsCanonicalUUIDFilters(t *testing.T) {
	const (
		tenant   = "30000000-0000-4000-8000-000000000001"
		reviewer = "30000000-0000-4000-8000-000000000002"
		exam     = "30000000-0000-4000-8000-00000000000a"
		question = "30000000-0000-4000-8000-00000000000b"
		task     = "30000000-0000-4000-8000-000000000003"
	)
	const assignedFilters = `AND ($3::uuid IS NULL OR exam_id=$3::uuid) AND ($4::uuid IS NULL OR question_id=$4::uuid)
ORDER BY last_opened_at DESC NULLS LAST,priority DESC,created_at LIMIT 1 FOR UPDATE SKIP LOCKED`
	const poolFilters = `AND ($2::uuid IS NULL OR exam_id=$2::uuid) AND ($3::uuid IS NULL OR question_id=$3::uuid)
ORDER BY priority DESC,created_at LIMIT 1 FOR UPDATE SKIP LOCKED`

	t.Run("empty exam filter is optional without enabling the pool", func(t *testing.T) {
		store, script := openReviewBatch34Store(t, []reviewBatch34Step{{
			name: "assigned", fragment: assignedFilters, columns: 1, args: []any{tenant, reviewer, nil, question},
		}})
		_, err := store.ClaimNextTask(t.Context(), tenant, reviewer, NextTaskInput{QuestionID: question}, ClaimTaskOptions{})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("empty assigned queue error=%v, want ErrNotFound", err)
		}
		assertReviewBatch34Script(t, script)
	})

	t.Run("pool filters apply before validating a new assignment", func(t *testing.T) {
		// 候选池命中后仍需检查实际任务的考试资格，拒绝时事务内没有领取写入。
		store, script := openReviewBatch34Store(t, []reviewBatch34Step{
			{name: "assigned", fragment: assignedFilters, columns: 1, args: []any{tenant, reviewer, exam, question}},
			{name: "pool", fragment: poolFilters, columns: 1, args: []any{tenant, exam, question}, rows: [][]driver.Value{{task}}},
			{name: "task exam", fragment: "SELECT exam_id::text FROM review_task", lock: true, columns: 1, args: []any{tenant, task}, rows: [][]driver.Value{{exam}}},
			{name: "assignee eligibility", fragment: "FOR SHARE OF u", columns: 3, args: []any{tenant, exam, "review:work", "grader", reviewer}},
		})
		_, err := store.ClaimNextTask(t.Context(), tenant, reviewer, NextTaskInput{ExamID: exam, QuestionID: question}, ClaimTaskOptions{AllowUnassigned: true})
		if !errors.Is(err, ErrForbidden) {
			t.Fatalf("new assignment error=%v, want ErrForbidden", err)
		}
		assertReviewBatch34Script(t, script)
	})

	t.Run("noncanonical filters never open either candidate range", func(t *testing.T) {
		for _, input := range []NextTaskInput{
			{ExamID: strings.ToUpper(exam), QuestionID: question},
			{ExamID: exam, QuestionID: "{" + question + "}"},
			{ExamID: "invalid"},
		} {
			store, script := openReviewBatch34Store(t, nil)
			_, err := store.ClaimNextTask(t.Context(), tenant, reviewer, input, ClaimTaskOptions{AllowUnassigned: true})
			if !errors.Is(err, ErrNotFound) || len(script.events) != 0 {
				t.Fatalf("filters=%#v error=%v SQL events=%v, want ErrNotFound without SQL", input, err, script.events)
			}
		}
	})
}

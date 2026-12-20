package review

import (
	"errors"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/pagination"
	"github.com/google/uuid"
)

func TestReviewIdentifiersRejectNoncanonicalInputBeforeQuery(t *testing.T) {
	store := NewPostgresStore(nil)
	for _, id := range []string{"", "bad", "10000000000040008000000000000001"} {
		if _, err := store.loadContext(t.Context(), "tenant", id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unexpected segment lookup for %q: %v", id, err)
		}
		tasks, err := store.ListGradingGroupTasks(t.Context(), "tenant", id, "reviewer")
		if err != nil || len(tasks) != 0 {
			t.Fatalf("invalid anchor %q returned %d tasks, error: %v", id, len(tasks), err)
		}
	}
}

func TestPostgresReviewListAndAggregateShareUUIDScope(t *testing.T) {
	f := newSubjectAssignmentFixture(t)
	store := NewPostgresStore(f.db)
	ctx := t.Context()
	exam, other := uuid.NewString(), uuid.NewString()
	reviewer, second := uuid.NewString(), uuid.NewString()
	const firstID = "10000000-0000-4000-8000-000000000001"
	const secondID = "10000000-0000-4000-8000-000000000002"
	const thirdID = "10000000-0000-4000-8000-000000000003"
	instant := time.Date(2026, 10, 2, 6, 25, 0, 0, time.UTC)
	f.insert("exam", map[string]any{"id": exam, "tenant_id": f.tenant, "school_id": f.school, "subject": "math", "name": "A"})
	f.insert("exam", map[string]any{"id": other, "tenant_id": f.tenant, "school_id": uuid.NewString(), "subject": "math", "name": "B"})
	for _, task := range []struct {
		id, exam string
		actor    any
	}{{firstID, exam, reviewer}, {secondID, exam, second}, {thirdID, other, nil}} {
		f.insert("review_task", map[string]any{"id": task.id, "tenant_id": f.tenant, "exam_id": task.exam,
			"question_id": uuid.NewString(), "question_no": "1", "answer_segment_id": uuid.NewString(), "submission_id": uuid.NewString(),
			"anonymous_code": "sample", "source": "manual", "assigned_to": task.actor, "priority": 3, "created_at": instant, "updated_at": instant,
			"status": "pending", "reason_code": "", "return_reason": "", "revision": 1, "grade_round": 1, "created_by": f.manager})
	}
	check := func(filter ListFilter, total int, ids ...string) {
		t.Helper()
		out, err := store.ListTasks(ctx, f.tenant, filter)
		if err != nil || len(out) != len(ids) {
			t.Fatalf("list %+v: got %d rows, want %d error=%v", filter, len(out), len(ids), err)
		}
		for i, id := range ids {
			if out[i].ID != id {
				t.Fatalf("unexpected row at %d: %s want %s", i, out[i].ID, id)
			}
		}
		counts, err := store.AggregateTasks(ctx, f.tenant, filter)
		if err != nil || counts.TotalCount != total || counts.StatusCounts["pending"] != total {
			t.Fatalf("aggregate %+v: got %+v error=%v want %d", filter, counts, err, total)
		}
	}
	alt := func(id string) string { return strings.ReplaceAll(id, "-", "") }
	check(ListFilter{ScopeMode: "assigned", ScopeActorID: alt(reviewer), ScopeTaskIDs: []string{alt(secondID), "bad"}}, 0)
	check(ListFilter{ScopeMode: "assigned", ScopeActorID: reviewer, ScopeTaskIDs: []string{"bad", secondID}}, 2, firstID, secondID)
	check(ListFilter{ScopeMode: "assigned", ScopeTaskIDs: []string{secondID}}, 1, secondID)
	check(ListFilter{ScopeMode: "class", ScopeExamIDs: []string{exam, alt(other)}}, 2, firstID, secondID)
	check(ListFilter{ScopeMode: "school", ScopeSchoolIDs: []string{alt(f.school), "invalid"}}, 0)
	scoped := ListFilter{ScopeMode: "school", ScopeSchoolIDs: []string{f.school, "bad"}, Limit: 1}
	check(scoped, 2, firstID)
	// 同时刻的同优先级任务按 UUID 续页，游标只缩小明细，汇总始终为可见范围内的总数。
	scoped.CursorPriority, scoped.CursorCreatedAt, scoped.CursorID = 3, instant, firstID
	check(scoped, 2, secondID)
	scoped.CursorID = alt(firstID)
	if _, err := store.ListTasks(ctx, f.tenant, scoped); !errors.Is(err, pagination.ErrInvalidCursor) {
		t.Fatalf("wrong invalid cursor result: %v", err)
	}
}

package review

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPostgresArbitrationNativeUUIDFiltersAndCursor(t *testing.T) {
	const (
		tenant = "30000000-0000-4000-8000-000000000001"
		task   = "30000000-0000-4000-8000-00000000000a"
		actor  = "30000000-0000-4000-8000-00000000000b"
		exam   = "30000000-0000-4000-8000-00000000000c"
		school = "30000000-0000-4000-8000-00000000000d"
	)
	now := time.Unix(1234, 0).UTC()
	for _, tc := range []struct {
		name, predicate string
		filter          ArbitrationFilter
		args            []any
	}{
		{
			name:      "ordinary cursor and authorization arrays use canonical matches",
			predicate: "AND ($6::uuid IS NULL OR (created_at, id) < ($5, $6::uuid))",
			filter: ArbitrationFilter{Status: "active", AssignedTo: actor, ExamID: exam, Limit: 3,
				CursorCreatedAt: now, CursorID: task, ScopeMode: "assigned", ScopeActorID: actor,
				ScopeSchoolIDs: []string{school, "invalid"}, ScopeExamIDs: []string{strings.ToUpper(exam)}, ScopeTaskIDs: []string{task, "{" + actor + "}"}},
			args: []any{tenant, "active", actor, exam, now, task, int64(3), "assigned", []string{school}, []string{}, actor, []string{task}, false},
		},
		{
			name:      "default tenant and optional UUID filters",
			predicate: "AND ($3::uuid IS NULL OR assigned_to = $3::uuid)",
			args:      []any{tenant, "", nil, nil, time.Time{}, nil, int64(0), "tenant", []string{}, []string{}, nil, []string{}, true},
		},
		{
			name:      "legacy noncanonical cursor and nonmatching actor stay distinct from empty",
			predicate: "AND (created_at < $5 OR (created_at = $5 AND id::text < $6))",
			filter:    ArbitrationFilter{CursorCreatedAt: now, CursorID: "legacy", ScopeMode: "assigned", ScopeActorID: strings.ToUpper(actor)},
			args:      []any{tenant, "", nil, nil, now, "legacy", int64(0), "assigned", []string{}, []string{}, nil, []string{}, false},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, script := openReviewBatch34Store(t, []reviewBatch34Step{
				{name: "arbitration UUID list", fragment: tc.predicate, args: tc.args},
			})
			rows, err := store.ListArbitrationTasks(t.Context(), tenant, tc.filter)
			if rows == nil || len(rows) != 0 || err != nil || script.next != 1 {
				t.Fatalf("tasks=%v err=%v SQL=%v, want an empty JSON list after one read", rows, err, script.events)
			}
		})
	}
	for _, tc := range []ArbitrationFilter{{AssignedTo: strings.ToUpper(actor)}, {ExamID: "{" + exam + "}"}} {
		store, script := openReviewBatch34Store(t, nil)
		rows, err := store.ListArbitrationTasks(t.Context(), tenant, tc)
		if rows == nil || len(rows) != 0 || err != nil || len(script.events) != 0 {
			t.Fatalf("invalid filter %#v: tasks=%v err=%v SQL=%v", tc, rows, err, script.events)
		}
	}
}

func TestPostgresArbitrationNoncanonicalIDDoesNotMatch(t *testing.T) {
	const id = "30000000-0000-4000-8000-00000000000a"
	for _, invalid := range []string{"invalid", strings.ToUpper(id), "{" + id + "}"} {
		store, script := openReviewBatch34Store(t, nil)
		if _, err := store.GetArbitrationTask(t.Context(), id, invalid); !errors.Is(err, ErrNotFound) {
			t.Fatalf("get %q: %v", invalid, err)
		}
		if _, err := store.AssignArbitrationTask(t.Context(), id, invalid, id, AssignArbitrationTaskInput{AssignedTo: id, ExpectedRevision: 1}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("assign %q: %v", invalid, err)
		}
		if len(script.events) != 0 {
			t.Fatalf("invalid arbitration read or assignment attempted SQL: %v", script.events)
		}
		// 提交仍要允许回执先处理重放；旧目标随后返回未找到，事务不能继续持锁或写成绩。
		if _, _, err := store.SubmitArbitration(t.Context(), id, invalid, id, SubmitArbitrationInput{Reason: "valid input", ExpectedRevision: 1}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("submit %q: %v", invalid, err)
		}
		assertReviewBatch34Script(t, script)
	}
}

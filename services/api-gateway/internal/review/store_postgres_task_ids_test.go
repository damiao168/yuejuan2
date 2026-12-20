package review

import (
	"errors"
	"testing"
)

func TestPostgresReviewFiltersPreserveEmptyAndMalformedIDSemantics(t *testing.T) {
	const valid = "19adb5ac-ea39-485e-91df-67d1a10e8392"
	if !validOptionalReviewIDs("", valid, "") {
		t.Fatal("empty optional filters must not narrow results")
	}

	store := NewPostgresStore(nil)
	for _, id := range []string{"malformed", "19ADB5AC-EA39-485E-91DF-67D1A10E8392"} {
		for _, filter := range []ListFilter{{ExamID: id}, {QuestionID: id}, {AssignedTo: id}} {
			tasks, err := store.ListTasks(t.Context(), valid, filter)
			if err != nil || tasks == nil || len(tasks) != 0 {
				t.Fatalf("nonmatching filter must return an empty result: %+v %v", tasks, err)
			}
			aggregate, err := store.AggregateTasks(t.Context(), valid, filter)
			if err != nil || aggregate.TotalCount != 0 || len(aggregate.StatusCounts) != 0 || aggregate.Reviewers == nil || len(aggregate.Reviewers) != 0 {
				t.Fatalf("nonmatching filter must return an empty aggregate: %+v %v", aggregate, err)
			}
		}
		if _, err := store.GetTask(t.Context(), valid, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("get malformed task ID: %v", err)
		}
		if _, err := store.AssignTask(t.Context(), valid, id, valid, AssignTaskInput{AssignedTo: valid, ExpectedRevision: 1}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("assign malformed task ID: %v", err)
		}
		if _, err := store.ReturnTask(t.Context(), valid, id, valid, ReturnTaskInput{Reason: "fixture", ExpectedRevision: 1}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("return malformed task ID: %v", err)
		}
	}
}

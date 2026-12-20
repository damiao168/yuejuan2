package grading

import (
	"errors"
	"testing"
)

func TestPostgresGradingRejectsNoncanonicalSegmentBeforeLookup(t *testing.T) {
	store := NewPostgresStore(nil)
	for _, id := range []string{"", "malformed", "19ADB5AC-EA39-485E-91DF-67D1A10E8392"} {
		if _, err := store.LoadContext(t.Context(), "tenant", id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("load grading context: %v", err)
		}
		if _, err := store.ListGrades(t.Context(), "tenant", id, GradeListFilter{}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("list grades: %v", err)
		}
	}
}

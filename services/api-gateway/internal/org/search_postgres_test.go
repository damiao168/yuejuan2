package org

import "testing"

func TestPostgresStudentSearchMatchesLiteralText(t *testing.T) {
	f := newCohortPostgresFixture(t)
	grade := f.grade(t, "", 2026, 10)
	class := f.class(t, grade, "literal-search")
	literal, err := f.store.CreateStudent(t.Context(), f.tenant, Student{
		SchoolID: f.school, ClassID: class.ID, StudentNo: "Roster___A", Name: `Score %%% \ archive`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateStudent(t.Context(), f.tenant, Student{
		SchoolID: f.school, ClassID: class.ID, StudentNo: "RosterXYZA", Name: "Score ABC archive",
	}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		query string
		want  int
	}{
		{query: "%%%", want: 1},
		{query: "___", want: 1},
		{query: "\\", want: 1},
		{query: "rOsTeR", want: 2},
		{query: "", want: 2},
	} {
		t.Run(tc.query, func(t *testing.T) {
			students, err := f.store.ListStudents(t.Context(), f.tenant, StudentListFilter{ClassID: class.ID, Query: tc.query})
			if err != nil {
				t.Fatal(err)
			}
			if len(students) != tc.want || (tc.want == 1 && students[0].ID != literal.ID) {
				t.Fatalf("search %q returned %+v, want %d matching students", tc.query, students, tc.want)
			}
		})
	}
}

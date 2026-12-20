package org

import (
	"errors"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

func TestPostgresRosterUUIDScopeAndCursor(t *testing.T) {
	f := newCohortPostgresFixture(t)
	ctx := t.Context()
	g := f.grade(t, "2026-2027", 2026, 10)
	a, b := f.class(t, g, "scope-a"), f.class(t, g, "scope-b")
	add := func(c Class, no string) Student {
		t.Helper()
		s, err := f.store.CreateStudent(ctx, f.tenant, Student{SchoolID: f.school, ClassID: c.ID, Name: "名单" + no, StudentNo: no})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	one, two := add(a, "01"), add(b, "02")
	check := func(filter StudentListFilter, want ...string) {
		t.Helper()
		rows, err := f.store.ListStudents(ctx, f.tenant, filter)
		if err != nil || len(rows) != len(want) {
			t.Fatalf("filter=%+v count=%d want=%d err=%v", filter, len(rows), len(want), err)
		}
		for i, id := range want {
			if rows[i].ID != id {
				t.Fatalf("filter=%+v row %d got=%s want=%s", filter, i, rows[i].ID, id)
			}
		}
	}
	// PostgreSQL 可解析无连字符的 UUID。过去的授权按标准写法精确匹配，改为数组绑定后也不能扩大授权。
	alt := func(id string) string { return strings.ReplaceAll(id, "-", "") }
	check(StudentListFilter{}, one.ID, two.ID)
	check(StudentListFilter{ClassID: "invalid"})
	check(StudentListFilter{ClassID: alt(a.ID)})
	check(StudentListFilter{RestrictClasses: true})
	check(StudentListFilter{RestrictClasses: true, ClassIDs: []string{alt(a.ID), "bad"}, StudentID: alt(two.ID)})
	check(StudentListFilter{RestrictClasses: true, ClassIDs: []string{a.ID, "bad", alt(b.ID)}, StudentID: "bad"}, one.ID)
	check(StudentListFilter{RestrictClasses: true, ClassIDs: []string{a.ID}, StudentID: two.ID}, one.ID, two.ID)
	check(StudentListFilter{RestrictClasses: true, ClassIDs: []string{a.ID}, StudentIDs: []string{two.ID}})
	check(StudentListFilter{RestrictClasses: true, StudentID: two.ID}, two.ID)
	check(StudentListFilter{CursorStudentNo: one.StudentNo, CursorID: one.ID, Limit: 1}, two.ID)
	if _, err := f.store.ListStudents(ctx, f.tenant, StudentListFilter{CursorStudentNo: "01", CursorID: alt(one.ID)}); !errors.Is(err, pagination.ErrInvalidCursor) {
		t.Fatalf("bad roster cursor: %v", err)
	}
	if _, err := f.store.ListTenants(ctx, f.tenant, false, TenantListFilter{CursorCode: "school", CursorID: "invalid"}); !errors.Is(err, pagination.ErrInvalidCursor) {
		t.Fatalf("bad tenant cursor: %v", err)
	}
	if years, err := f.store.ListAcademicYears(ctx, f.tenant, alt(f.school)); err != nil || len(years) != 0 {
		t.Fatalf("invalid school exposed %d years: %v", len(years), err)
	}
	if cohorts, err := f.store.ListGradeCohorts(ctx, f.tenant, alt(f.school)); err != nil || len(cohorts) != 0 {
		t.Fatalf("invalid school exposed %d cohorts: %v", len(cohorts), err)
	}
	if summary, err := f.store.OnboardingReadiness(ctx, f.tenant, []string{alt(f.school), "bad"}, false); err != nil || summary != (OnboardingReadinessSummary{}) {
		t.Fatalf("invalid school readiness: %+v err=%v", summary, err)
	}
	if summary, err := f.store.OnboardingReadiness(ctx, f.tenant, []string{f.school, "bad"}, false); err != nil || !summary.HasSchool || !summary.HasTeachingStructure || !summary.HasStudents {
		t.Fatalf("valid school readiness: %+v err=%v", summary, err)
	}
	if _, err := f.store.CreateClass(ctx, f.tenant, Class{SchoolID: f.school, GradeID: alt(g.ID), Name: "wrong", Code: "wrong"}); !errors.Is(err, ErrInvalidParent) {
		t.Fatalf("invalid class parent: %v", err)
	}
	if _, err := f.store.CreateStudent(ctx, f.tenant, Student{SchoolID: f.school, ClassID: alt(b.ID), Name: "wrong", StudentNo: "03"}); !errors.Is(err, ErrInvalidParent) {
		t.Fatalf("invalid student parent: %v", err)
	}
	if _, err := f.store.UpdateClass(ctx, f.tenant, alt(a.ID), ClassPatch{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("invalid class patch: %v", err)
	}
	if _, err := f.store.UpdateGrade(ctx, f.tenant, alt(g.ID), GradePatch{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("invalid grade patch: %v", err)
	}
	if _, err := f.store.UpdateStudent(ctx, f.tenant, alt(two.ID), StudentPatch{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("invalid student patch: %v", err)
	}
	result, err := f.store.ImportStudentsAtomic(ctx, f.tenant, []StudentImportRow{
		importStudentRow(2, "03", "合成学生", f.school, a.ID),
		importStudentRow(3, "04", "无效班级", f.school, "invalid"),
	})
	if err != nil || result.Committed || len(result.Errors) == 0 {
		t.Fatalf("invalid class import did not reject entire file: %+v err=%v", result, err)
	}
	check(StudentListFilter{}, one.ID, two.ID)
}

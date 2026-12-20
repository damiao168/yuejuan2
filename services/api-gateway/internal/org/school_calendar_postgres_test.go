package org

import (
	"errors"
	"testing"
)

func TestSchoolCalendarPostgresUsesTenantDateAndLegacyOverride(t *testing.T) {
	f := newCohortPostgresFixture(t)
	ctx := t.Context()
	f.db.SetMaxOpenConns(1)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// 固定隔离 schema 里的查询时钟，保留 PostgreSQL 的真实时区换算和年级读写。
	exec(`SELECT set_config('search_path', quote_ident(current_schema()) || ',pg_catalog', false)`)
	exec(`SET TIME ZONE 'UTC'`)
	exec(`CREATE FUNCTION statement_timestamp() RETURNS timestamptz LANGUAGE sql STABLE AS $$
	SELECT current_setting('edugrade.test_calendar_clock')::timestamptz
	$$`)
	setTime := func(instant string) {
		t.Helper()
		exec(`SELECT set_config('edugrade.test_calendar_clock', $1, false)`, instant)
	}
	assertSchoolYear := func(want int) {
		t.Helper()
		schools, err := f.store.ListSchools(ctx, f.tenant)
		if err != nil || len(schools) != 1 || schools[0].CurrentAcademicYearStart != want {
			t.Fatalf("schools=%+v err=%v, want one school starting in %d", schools, err, want)
		}
	}

	setTime("2026-08-31T15:59:59Z")
	assertSchoolYear(2025)
	setTime("2026-08-31T16:00:00Z")
	assertSchoolYear(2026)

	exec(`UPDATE tenant SET timezone='America/Los_Angeles', academic_year_start_month=4 WHERE id=$1`, f.tenant)
	setTime("2026-04-01T06:59:59Z")
	assertSchoolYear(2025)
	input := Grade{SchoolID: f.school, Name: "高一", EducationStage: "senior", EntryYear: 2026, LevelNo: 10}
	if _, err := f.store.CreateGrade(ctx, f.tenant, input); !errors.Is(err, ErrGradeEntryYearFuture) {
		t.Fatalf("grade before local April boundary: %v", err)
	}
	input.EntryYear = 2025
	grade, err := f.store.CreateGrade(ctx, f.tenant, input)
	if err != nil {
		t.Fatal(err)
	}
	assertYearDates := func(id, wantStart, wantEnd string, wantOverride bool) {
		t.Helper()
		var start, end string
		var override bool
		err := f.db.QueryRowContext(ctx, `SELECT starts_at::text, ends_at::text, is_current FROM academic_year WHERE id=$1`, id).Scan(&start, &end, &override)
		if err != nil || start != wantStart || end != wantEnd || override != wantOverride {
			t.Fatalf("stored academic year starts=%s ends=%s override=%t err=%v", start, end, override, err)
		}
	}
	assertYearDates(grade.AcademicYearID, "2025-04-01", "2026-03-31", false)

	setTime("2026-04-01T07:00:00Z")
	assertSchoolYear(2026)
	level := 11
	if _, err = f.store.UpdateGrade(ctx, f.tenant, grade.ID, GradePatch{LevelNo: &level}); err != nil {
		t.Fatal(err)
	}
	input.EntryYear = 2026
	nextGrade, err := f.store.CreateGrade(ctx, f.tenant, input)
	if err != nil {
		t.Fatal(err)
	}
	assertYearDates(nextGrade.AcademicYearID, "2026-04-01", "2027-03-31", false)
	assertListedYear := func(wantID string) {
		t.Helper()
		years, err := f.store.ListAcademicYears(ctx, f.tenant, f.school)
		if err != nil || len(years) != 2 {
			t.Fatalf("academic years=%+v err=%v", years, err)
		}
		for _, year := range years {
			if year.IsCurrent != (year.ID == wantID) {
				t.Fatalf("academic year=%+v, want only %s current", year, wantID)
			}
		}
	}
	assertListedYear(nextGrade.AcademicYearID)

	// 已标记的存量学年覆盖租户日历，后续新建其他学段也保留这条学年的日期。
	exec(`UPDATE academic_year SET is_current=true, starts_at='2025-04-05', ends_at='2026-03-29' WHERE id=$1`, grade.AcademicYearID)
	assertSchoolYear(2025)
	assertListedYear(grade.AcademicYearID)
	level = 10
	if _, err = f.store.UpdateGrade(ctx, f.tenant, grade.ID, GradePatch{LevelNo: &level}); err != nil {
		t.Fatal(err)
	}
	junior, err := f.store.CreateGrade(ctx, f.tenant, Grade{SchoolID: f.school, Name: "初一", EducationStage: "junior", EntryYear: 2025, LevelNo: 7})
	if err != nil || junior.AcademicYearID != grade.AcademicYearID {
		t.Fatalf("junior grade=%+v err=%v, want existing academic year %s", junior, err, grade.AcademicYearID)
	}
	assertYearDates(grade.AcademicYearID, "2025-04-05", "2026-03-29", true)
	otherSchool, err := f.store.CreateSchool(ctx, f.tenant, School{Name: "Synthetic branch school", Code: "branch"})
	if err != nil || otherSchool.CurrentAcademicYearStart != 2026 {
		t.Fatalf("other school=%+v err=%v, want tenant default starting in 2026", otherSchool, err)
	}
}

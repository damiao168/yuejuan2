package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/exam_student_attendance_rls_seed.sql
var examStudentAttendanceRLSSeed string

//go:embed testdata/exam_student_attendance_rls_verify.sql
var examStudentAttendanceRLSVerify string

func TestMigratePostgresExamStudentAttendanceTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000283_exam_blueprint_section_tenant_rls.sql", "000284_exam_student_attendance_tenant_rls.sql",
		examStudentAttendanceRLSSeed, examStudentAttendanceRLSVerify)
}

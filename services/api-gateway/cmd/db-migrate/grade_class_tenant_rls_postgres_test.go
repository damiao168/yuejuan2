package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/grade_class_rls_probe.sql
var gradeClassRLSProbe string

func TestMigratePostgresGradeClassTenantRLS(t *testing.T) {
	seed, assertions, found := strings.Cut(gradeClassRLSProbe, "-- AFTER MIGRATION")
	if !found {
		t.Fatal("grade and class probe is missing its migration boundary")
	}
	// 出勤夹具提供两个租户的在用年级和班级。升级前再提交软删记录，保留完整行用于升级后比较。
	testPostgresTenantRLSUpgrade(t, "000304_class_binding_tenant_rls.sql",
		"000305_grade_class_tenant_rls.sql", examStudentAttendanceRLSSeed+"\n"+seed, assertions)
}

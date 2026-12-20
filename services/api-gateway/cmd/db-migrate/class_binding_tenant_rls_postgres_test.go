package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/class_binding_rls_probe.sql
var classBindingRLSProbe string

func TestMigratePostgresClassBindingTenantRLS(t *testing.T) {
	seed, assertions, found := strings.Cut(classBindingRLSProbe, "-- AFTER MIGRATION")
	if !found {
		t.Fatal("class binding probe is missing its migration boundary")
	}
	// 沿用出勤夹具的两校草稿和学生，先提交原有班级关系，再由正式迁移器另开连接升级。
	testPostgresTenantRLSUpgrade(t, "000303_activity_event_tenant_rls.sql",
		"000304_class_binding_tenant_rls.sql", examStudentAttendanceRLSSeed+"\n"+seed, assertions)
}

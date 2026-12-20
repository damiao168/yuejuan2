package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/exam_material_rls_probe.sql
var examMaterialRLSProbe string

func TestMigratePostgresExamMaterialTenantRLS(t *testing.T) {
	// 对照升级前的完整历史行，再以真实运行身份验证试卷、答题卡和两类快照。
	seed, assertions, found := strings.Cut(examMaterialRLSProbe, "-- AFTER MIGRATION")
	if !found {
		t.Fatal("exam material probe is missing its migration boundary")
	}
	historicalRows := strings.Join([]string{questionAssessmentMaterialRLSSeed, subjectAssessmentConfigRLSSeed, seed}, "\n")
	testPostgresTenantRLSUpgrade(t, "000296_orchestration_evidence_tenant_rls.sql",
		"000297_exam_material_tenant_rls.sql", historicalRows, assertions)
}

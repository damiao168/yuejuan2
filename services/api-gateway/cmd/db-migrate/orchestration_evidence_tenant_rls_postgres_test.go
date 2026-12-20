package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/orchestration_evidence_rls_probe.sql
var orchestrationEvidenceRLSProbe string

func TestMigratePostgresOrchestrationEvidenceTenantRLS(t *testing.T) {
	// 两个历史租户保留三个表的原始记录，并使用真实低权身份核对旧子任务不能链接至另一租户的运行。
	seed, assertions, found := strings.Cut(orchestrationEvidenceRLSProbe, "-- AFTER MIGRATION")
	if !found {
		t.Fatal("orchestration probe is missing its migration boundary")
	}
	testPostgresTenantRLSUpgrade(t, "000295_subject_assessment_config_tenant_rls.sql",
		"000296_orchestration_evidence_tenant_rls.sql", questionAssessmentMaterialRLSSeed+"\n"+seed, assertions)
}

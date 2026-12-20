package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/grading_answer_rule_rls_seed.sql
var gradingAnswerRuleRLSSeed string

//go:embed testdata/grading_answer_rule_rls_verify.sql
var gradingAnswerRuleRLSVerify string

func TestMigratePostgresGradingAnswerRuleTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000285_processing_projection_tenant_rls.sql", "000286_grading_answer_rule_tenant_rls.sql",
		gradingAnswerRuleRLSSeed, gradingAnswerRuleRLSVerify)
}

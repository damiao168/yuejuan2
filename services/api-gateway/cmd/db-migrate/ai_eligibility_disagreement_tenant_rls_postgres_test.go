package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/ai_eligibility_disagreement_rls_seed.sql
var aiEligibilityDisagreementRLSSeed string

//go:embed testdata/ai_eligibility_disagreement_rls_verify.sql
var aiEligibilityDisagreementRLSVerify string

func TestMigratePostgresAIEligibilityDisagreementTenantRLS(t *testing.T) {
	// 复用已有的两租户、考试和答卷，再保存每个租户独立的策略、决策和分歧来源。
	testPostgresTenantRLSUpgrade(t, "000266_score_release_current_tenant_rls.sql",
		"000267_ai_eligibility_disagreement_tenant_rls.sql", scoreReleaseEvidenceRLSSeed+"\n"+aiEligibilityDisagreementRLSSeed, aiEligibilityDisagreementRLSVerify)
}

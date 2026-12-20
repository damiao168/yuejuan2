package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/paper_import_input_rls_seed.sql
var paperImportInputRLSSeed string

//go:embed testdata/paper_import_input_rls_verify.sql
var paperImportInputRLSVerify string

func TestMigratePostgresPaperImportInputTenantRLS(t *testing.T) {
	// 两个既有租户使用相同代次和来源版本，核对迁移保留各自的原始输入、公式结果和状态。
	testPostgresTenantRLSUpgrade(t, "000267_ai_eligibility_disagreement_tenant_rls.sql",
		"000268_paper_import_input_tenant_rls.sql", scoreReleaseEvidenceRLSSeed+"\n"+paperImportInputRLSSeed, paperImportInputRLSVerify)
}

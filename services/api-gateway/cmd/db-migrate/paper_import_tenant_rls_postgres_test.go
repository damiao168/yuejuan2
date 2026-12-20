package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/paper_import_rls_seed.sql
var paperImportRLSSeed string

//go:embed testdata/paper_import_rls_verify.sql
var paperImportRLSVerify string

func TestMigratePostgresPaperImportTenantRLS(t *testing.T) {
	// 在已有解析输入基础上保留新旧代次、冻结来源快照及已撤下的来源。
	testPostgresTenantRLSUpgrade(t, "000290_page_registration_correction_tenant_rls.sql",
		"000291_paper_import_tenant_rls.sql", scoreReleaseEvidenceRLSSeed+"\n"+paperImportInputRLSSeed+"\n"+paperImportRLSSeed,
		paperImportRLSVerify)
}

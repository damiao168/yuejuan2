package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/exam_template_rls_seed.sql
var examTemplateRLSSeed string

//go:embed testdata/exam_template_rls_verify.sql
var examTemplateRLSVerify string

func TestMigratePostgresExamTemplateTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000288_file_reconciliation_finding_tenant_rls.sql", "000289_exam_template_tenant_rls.sql",
		examTemplateRLSSeed, examTemplateRLSVerify)
}

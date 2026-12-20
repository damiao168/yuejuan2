package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/file_reconciliation_finding_rls_seed.sql
var fileReconciliationFindingRLSSeed string

//go:embed testdata/file_reconciliation_finding_rls_verify.sql
var fileReconciliationFindingRLSVerify string

func TestMigratePostgresFileReconciliationFindingTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000287_processing_projection_cursor_tenant_rls.sql", "000288_file_reconciliation_finding_tenant_rls.sql",
		fileReconciliationFindingRLSSeed, fileReconciliationFindingRLSVerify)
}

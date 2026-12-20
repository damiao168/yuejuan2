package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/processing_projection_cursor_rls_seed.sql
var processingProjectionCursorRLSSeed string

//go:embed testdata/processing_projection_cursor_rls_verify.sql
var processingProjectionCursorRLSVerify string

func TestMigratePostgresProcessingProjectionCursorTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000286_grading_answer_rule_tenant_rls.sql", "000287_processing_projection_cursor_tenant_rls.sql",
		processingProjectionCursorRLSSeed, processingProjectionCursorRLSVerify)
}

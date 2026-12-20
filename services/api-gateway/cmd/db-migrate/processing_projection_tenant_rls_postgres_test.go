package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/processing_projection_rls_seed.sql
var processingProjectionRLSSeed string

//go:embed testdata/processing_projection_rls_verify.sql
var processingProjectionRLSVerify string

func TestMigratePostgresProcessingProjectionTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000284_exam_student_attendance_tenant_rls.sql", "000285_processing_projection_tenant_rls.sql",
		processingProjectionRLSSeed, processingProjectionRLSVerify)
}

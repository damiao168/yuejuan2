package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/page_registration_correction_rls_seed.sql
var pageRegistrationCorrectionRLSSeed string

//go:embed testdata/page_registration_correction_rls_verify.sql
var pageRegistrationCorrectionRLSVerify string

func TestMigratePostgresPageRegistrationCorrectionTenantRLS(t *testing.T) {
	// 沿用两个租户的采集与配准外键链，在启用 RLS 前保留一条草稿和一条含正式预览资产的校正记录。
	testPostgresTenantRLSUpgrade(t, "000289_exam_template_tenant_rls.sql", "000290_page_registration_correction_tenant_rls.sql",
		captureDecodeUploadIntentSeed+"\n"+registrationUploadIntentSeed+"\n"+pageRegistrationCorrectionRLSSeed,
		pageRegistrationCorrectionRLSVerify)
}

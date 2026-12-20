package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/capture_page_processing_rls_seed.sql
var capturePageProcessingRLSSeed string

//go:embed testdata/capture_page_processing_rls_verify.sql
var capturePageProcessingRLSVerify string

func TestMigratePostgresCapturePageProcessingTenantRLS(t *testing.T) {
	// 升级前先保存两个租户的三类处理运行。测试迁移后由普通运行角色分别读写。
	testPostgresTenantRLSUpgrade(t, "000291_paper_import_tenant_rls.sql", "000292_capture_page_processing_tenant_rls.sql",
		captureDecodeUploadIntentSeed+"\n"+registrationUploadIntentSeed+"\n"+capturePageProcessingRLSSeed,
		capturePageProcessingRLSVerify)
}

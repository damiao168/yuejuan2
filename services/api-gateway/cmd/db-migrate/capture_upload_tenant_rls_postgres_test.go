package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/capture_upload_rls_seed.sql
var captureUploadRLSSeed string

//go:embed testdata/capture_upload_rls_verify.sql
var captureUploadRLSVerify string

func TestMigratePostgresCaptureUploadTenantRLS(t *testing.T) {
	// 升级前保存两个租户的续传检查点和实际字节，升级后以运行角色验证历史和后续写入。
	testPostgresTenantRLSUpgrade(t, "000293_capture_material_tenant_rls.sql", "000294_capture_upload_tenant_rls.sql",
		captureDecodeUploadIntentSeed+"\n"+captureUploadRLSSeed, captureUploadRLSVerify)
}

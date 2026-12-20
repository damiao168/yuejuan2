package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/capture_material_rls_seed.sql
var captureMaterialRLSSeed string

//go:embed testdata/capture_material_rls_verify.sql
var captureMaterialRLSVerify string

func TestMigratePostgresCaptureMaterialTenantRLS(t *testing.T) {
	// 保留两个租户已绑定答卷页的采集链。切到运行角色读取历史记录并重新创建同租户材料。
	testPostgresTenantRLSUpgrade(t, "000292_capture_page_processing_tenant_rls.sql", "000293_capture_material_tenant_rls.sql",
		captureDecodeUploadIntentSeed+"\n"+registrationUploadIntentSeed+"\n"+captureMaterialRLSSeed, captureMaterialRLSVerify)
}

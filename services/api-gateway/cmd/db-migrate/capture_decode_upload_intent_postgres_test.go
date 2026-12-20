package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/capture_decode_upload_intent_seed.sql
var captureDecodeUploadIntentSeed string

//go:embed testdata/capture_decode_upload_intent_verify.sql
var captureDecodeUploadIntentVerify string

func TestMigratePostgresCaptureDecodeUploadIntent(t *testing.T) {
	// 升级前留下真实的采集文件和历史任务，核对新表为空且旧任务未因新增意图被改写。
	testPostgresTenantRLSUpgrade(t, "000279_math_understanding_tenant_rls.sql", "000280_capture_decode_upload_intent.sql",
		captureDecodeUploadIntentSeed, captureDecodeUploadIntentVerify)
}

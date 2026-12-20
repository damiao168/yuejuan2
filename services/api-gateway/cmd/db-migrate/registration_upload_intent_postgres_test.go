package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/registration_upload_intent_seed.sql
var registrationUploadIntentSeed string

//go:embed testdata/registration_upload_intent_verify.sql
var registrationUploadIntentVerify string

func TestMigratePostgresRegistrationUploadIntent(t *testing.T) {
	// 从已有双租户采集数据建立历史配准运行和正式代理资产，升级后检查原记录及新槽位。
	testPostgresTenantRLSUpgrade(t, "000280_capture_decode_upload_intent.sql", "000281_registration_upload_intent.sql",
		captureDecodeUploadIntentSeed+"\n"+registrationUploadIntentSeed, registrationUploadIntentVerify)
}

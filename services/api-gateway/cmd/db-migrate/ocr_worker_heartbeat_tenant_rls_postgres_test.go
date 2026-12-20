package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/ocr_worker_heartbeat_rls_probe.sql
var ocrWorkerHeartbeatRLSProbe string

func TestMigratePostgresOCRWorkerHeartbeatTenantRLS(t *testing.T) {
	seed, assertions, found := strings.Cut(ocrWorkerHeartbeatRLSProbe, "-- AFTER MIGRATION")
	if !found {
		t.Fatal("OCR and heartbeat probe is missing its migration boundary")
	}
	// 两所学校已有答卷和答题页。使用相同的 Worker 实例名与命令键，检验它们的历史事实不会混在一起。
	testPostgresTenantRLSUpgrade(t, "000301_worker_runtime_tenant_rls.sql",
		"000302_ocr_worker_heartbeat_tenant_rls.sql", processingProjectionRLSSeed+"\n"+seed, assertions)
}

package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/activity_event_rls_probe.sql
var activityEventRLSProbe string

func TestMigratePostgresActivityEventTenantRLS(t *testing.T) {
	seed, assertions, found := strings.Cut(activityEventRLSProbe, "-- AFTER MIGRATION")
	if !found {
		t.Fatal("activity probe is missing its migration boundary")
	}
	// 先在旧库经审计触发器生成历史活动。升级后核对原始行、低权限投影和失败恢复。
	testPostgresTenantRLSUpgrade(t, "000302_ocr_worker_heartbeat_tenant_rls.sql",
		"000303_activity_event_tenant_rls.sql", questionAssessmentMaterialRLSSeed+"\n"+seed, assertions)
}

package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/worker_runtime_rls_probe.sql
var workerRuntimeRLSProbe string

func TestMigratePostgresWorkerRuntimeTenantRLS(t *testing.T) {
	seed, assertions, found := strings.Cut(workerRuntimeRLSProbe, "-- AFTER MIGRATION")
	if !found {
		t.Fatal("worker runtime probe is missing its migration boundary")
	}
	// 先提交旧版本的任务和尝试。策略生效后，受限运行角色应读到原始租约和回执。
	testPostgresTenantRLSUpgrade(t, "000300_exam_session_report_tenant_rls.sql",
		"000301_worker_runtime_tenant_rls.sql", seed, assertions)
}

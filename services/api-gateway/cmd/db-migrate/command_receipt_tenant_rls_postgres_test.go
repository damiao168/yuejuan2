package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/command_receipt_rls_probe.sql
var commandReceiptRLSProbe string

func TestMigratePostgresCommandReceiptTenantRLS(t *testing.T) {
	seed, assertions, found := strings.Cut(commandReceiptRLSProbe, "-- AFTER MIGRATION")
	if !found {
		t.Fatal("command receipt probe is missing its migration boundary")
	}
	// 先提交可恢复的请求和完成结果，隔连接升级后核对原始字段与两个租户的读写边界。
	testPostgresTenantRLSUpgrade(t, "000305_grade_class_tenant_rls.sql",
		"000306_command_receipt_tenant_rls.sql", seed, assertions)
}

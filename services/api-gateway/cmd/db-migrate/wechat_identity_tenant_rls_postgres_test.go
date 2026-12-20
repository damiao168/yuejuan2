package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/wechat_identity_rls_probe.sql
var wechatIdentityRLSProbe string

func TestMigratePostgresWechatIdentityTenantRLS(t *testing.T) {
	seed, verify, ok := strings.Cut(wechatIdentityRLSProbe, "-- AFTER MIGRATION")
	if !ok {
		t.Fatal("missing WeChat identity migration boundary")
	}
	testPostgresTenantRLSUpgrade(t, examQuestionRLSMigration, "000311_wechat_identity_tenant_rls.sql", seed, verify)
}

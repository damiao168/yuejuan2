package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/wechat_challenge_tenant_rls_probe.sql
var wechatChallengeTenantRLSProbe string

func TestMigratePostgresWechatChallengeTenantRLS(t *testing.T) {
	seed, verify, ok := strings.Cut(wechatChallengeTenantRLSProbe, "-- AFTER MIGRATION")
	if !ok {
		t.Fatal("missing WeChat challenge migration boundary")
	}
	testPostgresTenantRLSUpgrade(t, "000312_credential_tenant_rls.sql", "000313_wechat_challenge_tenant_rls.sql", seed, verify)
}

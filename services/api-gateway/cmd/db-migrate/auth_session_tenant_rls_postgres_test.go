package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/auth_session_tenant_rls_probe.sql
var authSessionTenantRLSProbe string

func TestMigratePostgresAuthSessionTenantRLS(t *testing.T) {
	seed, verify, ok := strings.Cut(authSessionTenantRLSProbe, "-- AFTER MIGRATION")
	if !ok {
		t.Fatal("missing auth session migration boundary")
	}
	testPostgresTenantRLSUpgrade(t, "000314_wechat_authorization_revocation.sql", "000315_auth_session_tenant_rls.sql", seed, verify)
}

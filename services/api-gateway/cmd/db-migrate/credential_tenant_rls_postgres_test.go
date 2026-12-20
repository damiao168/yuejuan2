package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/credential_tenant_rls_probe.sql
var credentialTenantRLSProbe string

func TestMigratePostgresCredentialTenantRLS(t *testing.T) {
	seed, verify, ok := strings.Cut(credentialTenantRLSProbe, "-- AFTER MIGRATION")
	if !ok {
		t.Fatal("missing credential migration boundary")
	}
	testPostgresTenantRLSUpgrade(t, "000311_wechat_identity_tenant_rls.sql", "000312_credential_tenant_rls.sql", seed, verify)
}

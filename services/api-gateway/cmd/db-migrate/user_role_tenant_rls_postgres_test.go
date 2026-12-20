package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/user_role_tenant_rls_probe.sql
var userRoleTenantRLSProbe string

func TestMigratePostgresUserRoleTenantRLS(t *testing.T) {
	seed, verify, ok := strings.Cut(userRoleTenantRLSProbe, "-- AFTER MIGRATION")
	if !ok {
		t.Fatal("missing user role migration boundary")
	}
	testPostgresTenantRLSUpgrade(t, "000315_auth_session_tenant_rls.sql", "000316_user_role_tenant_rls.sql", seed, verify)
}

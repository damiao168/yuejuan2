package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/role_permission_tenant_rls_probe.sql
var rolePermissionTenantRLSProbe string

func TestMigratePostgresRolePermissionTenantRLS(t *testing.T) {
	seed, verify, ok := strings.Cut(rolePermissionTenantRLSProbe, "-- AFTER MIGRATION")
	if !ok {
		t.Fatal("missing role permission migration boundary")
	}
	testPostgresTenantRLSUpgrade(t, "000316_user_role_tenant_rls.sql", "000317_role_permission_tenant_rls.sql", seed, verify)
}

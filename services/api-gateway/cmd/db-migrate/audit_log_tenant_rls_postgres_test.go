package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/audit_log_tenant_rls_probe.sql
var auditLogTenantRLSProbe string

func TestMigratePostgresAuditLogTenantRLS(t *testing.T) {
	seed, verify, ok := strings.Cut(auditLogTenantRLSProbe, "-- AFTER MIGRATION")
	if !ok {
		t.Fatal("missing audit log migration boundary")
	}
	testPostgresTenantRLSUpgrade(t, "000317_role_permission_tenant_rls.sql", "000318_audit_log_tenant_rls.sql", seed, verify)
}

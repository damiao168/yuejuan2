package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/account_tenant_rls_probe.sql
var accountTenantRLSProbe string

func TestMigratePostgresAccountTenantRLS(t *testing.T) {
	seed, verify, ok := strings.Cut(accountTenantRLSProbe, "-- AFTER MIGRATION")
	if !ok {
		t.Fatal("missing account migration boundary")
	}
	testPostgresTenantRLSUpgrade(t, "000320_school_tenant_rls.sql", "000321_account_tenant_rls.sql", seed, verify)
}

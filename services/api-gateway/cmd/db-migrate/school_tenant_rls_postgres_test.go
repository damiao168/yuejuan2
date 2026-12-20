package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/school_tenant_rls_probe.sql
var schoolTenantRLSProbe string

func TestMigratePostgresSchoolTenantRLS(t *testing.T) {
	seed, verify, ok := strings.Cut(schoolTenantRLSProbe, "-- AFTER MIGRATION")
	if !ok {
		t.Fatal("missing school migration boundary")
	}
	testPostgresTenantRLSUpgrade(t, "000319_wechat_observed_device.sql", "000320_school_tenant_rls.sql", seed, verify)
}

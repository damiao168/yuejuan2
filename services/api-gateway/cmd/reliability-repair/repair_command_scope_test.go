package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestPaperImportRepairCommandValidatesScopeBeforeConnecting(t *testing.T) {
	const tenant = "a90cb17f-5b03-47d2-b34a-35e851976ea4"
	const secret = "synthetic-database-password"
	const invalidDSN = "postgres://repair:" + secret + "@localhost/example_test?sslmode=" + secret
	t.Setenv("EDUGRADE_DATABASE_URL", invalidDSN)

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing tenant", nil, "valid tenant-id"},
		{"maintenance marker", []string{"--tenant-id", "maintenance"}, "valid tenant-id"},
		{"zero tenant", []string{"--tenant-id", "00000000-0000-0000-0000-000000000000"}, "valid tenant-id"},
		{"bad import", []string{"--tenant-id", tenant, "--import-id", "bad"}, "import-id must be a valid UUID"},
		{"bad exam", []string{"--tenant-id", tenant, "--exam-id", "bad"}, "exam-id must be a valid UUID"},
		{"positional value", []string{"--tenant-id", tenant, invalidDSN}, "use named flags"},
		{"invalid flag", []string{"--apply=" + secret}, "invalid reliability-repair flags"},
		{"invalid DSN", []string{"--tenant-id", strings.ToUpper(tenant)}, "invalid tenant repair database configuration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output, help bytes.Buffer
			err := runRepairCommand(tc.args, &output, &help)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), secret) ||
				output.Len() != 0 || help.Len() != 0 {
				t.Fatal("repair returned an unexpected diagnostic or exposed a credential")
			}
		})
	}
}

func TestPaperImportRepairCommandHelpKeepsCredentialsPrivate(t *testing.T) {
	const secret = "synthetic-repair-help-password"
	t.Setenv("EDUGRADE_DATABASE_URL", "postgres://repair:"+secret+"@localhost/example_test")
	var output, help bytes.Buffer
	if err := runRepairCommand([]string{"--help"}, &output, &help); err != nil {
		t.Fatal(err)
	}
	if output.Len() != 0 || strings.Contains(help.String(), secret) ||
		!strings.Contains(help.String(), "EDUGRADE_DATABASE_URL") || !strings.Contains(help.String(), "tenant-id") {
		t.Fatal("repair help is missing usage or exposes a credential")
	}
}

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestRotateModelKeysHelpKeepsDatabaseCredentialsPrivate(t *testing.T) {
	const secret = "synthetic-database-password-for-rotation-test"
	t.Setenv("EDUGRADE_DATABASE_URL", "postgres://maintenance:"+secret+"@localhost/fixture")
	var output, help bytes.Buffer
	if err := rotateModelKeys([]string{"--help"}, &output, &help); err != nil {
		t.Fatal(err)
	}
	if help.Len() == 0 || output.Len() != 0 || strings.Contains(help.String(), secret) || !strings.Contains(help.String(), "EDUGRADE_DATABASE_URL") {
		t.Fatal("rotation help is missing usage or exposes database credentials")
	}
}

func TestRotateModelKeysInvalidInputKeepsCredentialsPrivate(t *testing.T) {
	const secret = "synthetic-database-password-for-rotation-test"
	const invalidDSN = "postgres://maintenance:" + secret + "@localhost/fixture?sslmode=" + secret
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY", "synthetic-model-master-key-for-rotation-test")
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY_FILE", "")
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_KEYS", "")
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_KEYS_FILE", "")
	t.Setenv("EDUGRADE_DATABASE_URL", invalidDSN)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"misplaced DSN", []string{"--timeout", invalidDSN}, "invalid rotate-model-keys flags"},
		{"invalid DSN", []string{"--tenant-id", "a90cb17f-5b03-47d2-b34a-35e851976ea4"}, "invalid model credential maintenance database configuration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output, help bytes.Buffer
			err := rotateModelKeys(tc.args, &output, &help)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), secret) || output.Len() != 0 || help.Len() != 0 {
				t.Fatal("rotation returned unexpected output or exposed a credential")
			}
		})
	}
}

func TestRotationDiagnosticKeepsPostgresRowDataPrivate(t *testing.T) {
	err := rotationDiagnostic(&pgconn.PgError{Code: "23514", Message: "synthetic row data"})
	if err == nil || err.Error() != "model credential maintenance database error (SQLSTATE 23514)" {
		t.Fatal("rotation must report the SQLSTATE without server-supplied data")
	}
}

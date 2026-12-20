package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestOutboxArchiveCandidateCommandRejectsUnboundedOrMutatingFlags(t *testing.T) {
	const secret = "synthetic-outbox-password"
	t.Setenv("EDUGRADE_DATABASE_URL", "postgres://fixture:"+secret+"@localhost/test?sslmode="+secret)
	var output, help bytes.Buffer
	if err := reportOutboxArchiveCandidates([]string{"--help"}, &output, &help); err != nil ||
		!strings.Contains(help.String(), "-published-before") || strings.Contains(help.String(), secret) {
		t.Fatalf("incorrect help or exposed DSN: %v", err)
	}
	valid := []string{"--tenant-id", "00000000-0000-0000-0000-000000000001", "--published-before", "2026-11-01T00:00:00+08:00"}
	for _, args := range [][]string{nil, {"--tenant-id", "invalid"}, {"--published-before", "2026-11-01"},
		append(valid, "--limit=501"), append(valid, "--apply"), valid} {
		err := reportOutboxArchiveCandidates(args, &output, &help)
		if err == nil || strings.Contains(err.Error(), secret) || output.Len() != 0 {
			t.Fatal("invalid report invocation produced an output or exposed a DSN")
		}
	}
}

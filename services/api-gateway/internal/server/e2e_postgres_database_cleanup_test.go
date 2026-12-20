package server

import (
	"context"
	"fmt"
	"io"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestPostgresCloneCreationResultUncertain(t *testing.T) {
	for name, test := range map[string]struct {
		err  error
		want bool
	}{
		"success":              {},
		"client_timeout":       {err: context.DeadlineExceeded, want: true},
		"transport_disconnect": {err: fmt.Errorf("read result: %w", io.EOF), want: true},
		"server_timeout":       {err: &pgconn.PgError{Code: "57014"}},
		"existing_database":    {err: fmt.Errorf("create database: %w", &pgconn.PgError{Code: "42P04"})},
	} {
		t.Run(name, func(t *testing.T) {
			if got := e2ePostgresCreateResultUncertain(test.err); got != test.want {
				t.Fatalf("uncertain=%t for %v, want %t", got, test.err, test.want)
			}
		})
	}
}

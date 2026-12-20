package main

import (
	"context"
	"errors"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/config"
)

func TestProvisionRefusesNonTestEnvironmentBeforeOpeningDatabase(t *testing.T) {
	for _, environment := range []string{"", "local", "development", "production", "TEST"} {
		t.Run(environment, func(t *testing.T) {
			cfg := config.Config{Service: config.ServiceConfig{Environment: environment}, Postgres: config.PostgresConfig{DSN: "invalid://no-database"}}
			if err := provision(context.Background(), cfg); !errors.Is(err, errTestEnvironmentRequired) {
				t.Fatalf("non-test provisioning must stop before parsing the database URL: %v", err)
			}
		})
	}
}

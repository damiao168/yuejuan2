package db

import (
	"context"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"github.com/jackc/pgx/v5"
)

func TestSQLOperationDoesNotExposeStatementText(t *testing.T) {
	tests := map[string]string{
		"SELECT * FROM student WHERE name = 'secret'": "select",
		"\nUPDATE exam SET status = $1":               "update",
		"student private answer":                      "other",
		"":                                            "unknown",
	}
	for statement, expected := range tests {
		if actual := sqlOperation(statement); actual != expected {
			t.Fatalf("sqlOperation(%q)=%q, want %q", statement, actual, expected)
		}
	}
}

func TestOpenPostgresAppliesBoundedPoolAndSessionTimeouts(t *testing.T) {
	cfg := config.PostgresConfig{
		DSN:              "postgres://test:test@127.0.0.1:5432/test?sslmode=disable",
		MaxOpenConns:     7,
		MaxIdleConns:     3,
		ConnMaxLifetime:  20 * time.Minute,
		ConnMaxIdleTime:  2 * time.Minute,
		StatementTimeout: 30 * time.Second,
		LockTimeout:      2 * time.Second,
	}
	database, closeDatabase, err := OpenPostgres(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if database.Stats().MaxOpenConnections != 7 {
		t.Fatalf("unexpected connection ceiling: %d", database.Stats().MaxOpenConnections)
	}
	connConfig, err := newPostgresConnConfig(cfg, postgresBusiness)
	if err != nil {
		t.Fatal(err)
	}
	if connConfig.RuntimeParams["statement_timeout"] != "30000ms" || connConfig.RuntimeParams["lock_timeout"] != "2000ms" {
		t.Fatalf("unexpected PostgreSQL session timeouts: %#v", connConfig.RuntimeParams)
	}
	if err := closeDatabase(); err != nil {
		t.Fatal(err)
	}
	if err := closeDatabase(); err != nil {
		t.Fatal("database cleanup must be idempotent")
	}
}

func TestTenantCommandPostgresPreservesSessionTimeouts(t *testing.T) {
	const dsn = "postgres://test:test@127.0.0.1:5432/test?sslmode=disable"
	for _, suffix := range []string{"", "&statement_timeout=13s&lock_timeout=450"} {
		cfg := config.PostgresConfig{DSN: dsn + suffix, TenantRLSEnabled: true}
		conn, err := newPostgresConnConfig(cfg, postgresTenantCommand)
		if err != nil {
			t.Fatal(err)
		}
		statement, hasStatement := conn.RuntimeParams["statement_timeout"]
		lock, hasLock := conn.RuntimeParams["lock_timeout"]
		if conn.RuntimeParams["edugrade.tenant_id"] != tenantUnscopedSetting {
			t.Fatal("tenant command must start without a school")
		}
		if suffix == "" && (hasStatement || hasLock) {
			t.Fatal("tenant command must leave database or role timeouts in effect")
		}
		if suffix != "" && (statement != "13s" || lock != "450") {
			t.Fatal("tenant command changed timeouts supplied by the operator")
		}
	}
}

func TestPostgresDurationUsesBoundedMillisecondFormat(t *testing.T) {
	if actual := postgresDuration(1500 * time.Millisecond); actual != "1500ms" {
		t.Fatalf("unexpected PostgreSQL duration: %s", actual)
	}
}

func TestMaintenancePostgresPreservesLowerLimitsAndCapsLargePools(t *testing.T) {
	for _, test := range []struct{ requested, expected int }{{0, 4}, {2, 2}, {10, 4}} {
		cfg := config.PostgresConfig{
			DSN:              "postgres://test:test@127.0.0.1:5432/test?sslmode=disable",
			MaxOpenConns:     test.requested,
			TenantRLSEnabled: true,
		}
		database, closeDatabase, err := OpenMaintenancePostgres(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = closeDatabase() })
		if got := database.Stats().MaxOpenConnections; got != test.expected {
			t.Fatalf("maintenance pool configured max=%d, got %d, want %d", test.requested, got, test.expected)
		}
	}
}

func TestTenantSettingFailsClosedUnlessExplicitlyScoped(t *testing.T) {
	if setting := tenantSettingFromContext(context.Background()); setting != tenantUnscopedSetting {
		t.Fatalf("unscoped context setting=%q", setting)
	}
	if setting := tenantSettingFromContext(WithTenant(context.Background(), "tenant-1")); setting != "tenant-1" {
		t.Fatalf("tenant context setting=%q", setting)
	}
	if setting := tenantSettingFromContext(WithTenantMaintenance(context.Background())); setting != tenantMaintenanceSetting {
		t.Fatalf("maintenance context setting=%q", setting)
	}
	if setting := tenantSettingFromContext(WithTenant(context.Background(), tenantMaintenanceSetting)); setting != tenantUnscopedSetting {
		t.Fatalf("tenant identifier must not select maintenance scope: %q", setting)
	}
}

func TestTenantSetupDoesNotCountAsBusinessQuery(t *testing.T) {
	observed := 0
	switches := 0
	tracer := queryTracer{observer: QueryObserver{
		Observe:                 func(string, string, time.Duration, bool) { observed++ },
		ObserveRLSContextSwitch: func() { switches++ },
	}}
	for _, query := range []string{
		"SET ROLE " + tenantRuntimeRole,
		"SET LOCAL ROLE " + tenantRuntimeRole,
		"SELECT set_config('edugrade.tenant_id',$1,true)",
		"SELECT set_config('edugrade.tenant_id',$1,false)",
		"SELECT 1",
	} {
		ctx := tracer.TraceQueryStart(context.Background(), nil, pgx.TraceQueryStartData{SQL: query})
		tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})
	}
	if observed != 1 {
		t.Fatalf("observed business queries=%d, want 1", observed)
	}
	if switches != 2 {
		t.Fatalf("observed tenant binding attempts=%d, want 2", switches)
	}
}

package config

import (
	"strings"
	"testing"
)

func TestWorkerAttemptRetentionRequiresExplicitOptInAndTenantRLS(t *testing.T) {
	t.Setenv("EDUGRADE_ENV", "development")
	t.Setenv("EDUGRADE_ENABLE_EMBEDDED_WORKERS", "false")
	t.Setenv("EDUGRADE_WORKER_ATTEMPT_RETENTION_ENABLED", "")
	t.Setenv("EDUGRADE_POSTGRES_TENANT_RLS", "false")
	cfg, err := LoadWorker("")
	if err != nil || cfg.WorkerAttemptRetentionEnabled {
		t.Fatalf("default retention enabled=%v err=%v", cfg.WorkerAttemptRetentionEnabled, err)
	}
	t.Setenv("EDUGRADE_WORKER_ATTEMPT_RETENTION_ENABLED", "true")
	if _, err := LoadWorker(""); err == nil || !strings.Contains(err.Error(), "requires EDUGRADE_POSTGRES_TENANT_RLS=true") {
		t.Fatalf("missing RLS error = %v", err)
	}
	t.Setenv("EDUGRADE_POSTGRES_TENANT_RLS", "true")
	cfg, err = LoadWorker("")
	if err != nil || !cfg.WorkerAttemptRetentionEnabled {
		t.Fatalf("explicit retention enabled=%v err=%v", cfg.WorkerAttemptRetentionEnabled, err)
	}
}

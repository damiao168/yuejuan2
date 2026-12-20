package server

import (
	"database/sql"
	"strings"
	"testing"
)

func TestWorkerAttemptRetentionRequiresMaintenanceAndDefaultsOff(t *testing.T) {
	workers := &backgroundWorkers{}
	infra := &Infrastructure{}
	infra.startWorkerAttemptRetention(workers)
	if len(workers.loops) != 0 {
		t.Fatal("default configuration scheduled a retention mutation")
	}
	infra.Config.WorkerAttemptRetentionEnabled = true
	infra.Config.Postgres.TenantRLSEnabled = true
	// 登记循环时尚未启动定时器，也不访问数据库。
	infra.MaintenanceDB = new(sql.DB)
	infra.startWorkerAttemptRetention(workers)
	if len(workers.loops) != 1 || workers.loops[0].name != "worker_attempt_retention" || workers.loops[0].run == nil {
		t.Fatal("explicit opt-in did not register the standalone retention loop")
	}

	// 每次只撤掉一个前提，以免其他拒绝条件掩盖缺失的校验。
	for _, tc := range []struct {
		name    string
		disable func(*Infrastructure)
	}{
		{"missing maintenance pool", func(i *Infrastructure) { i.MaintenanceDB = nil }},
		{"tenant RLS disabled", func(i *Infrastructure) { i.Config.Postgres.TenantRLSEnabled = false }},
		{"embedded worker", func(i *Infrastructure) { i.Config.EnableEmbeddedWorkers = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := *infra
			tc.disable(&candidate)
			_, err := candidate.startBackgroundWorkers(t.Context(), ApplicationModules{}, 1)
			if err == nil || !strings.Contains(err.Error(), "worker attempt retention requires") {
				t.Fatalf("expected retention configuration to be rejected, got %v", err)
			}
		})
	}
}

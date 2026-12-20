package server

import (
	"context"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func (i *Infrastructure) startWorkerAttemptRetention(workers *backgroundWorkers) {
	if !i.Config.WorkerAttemptRetentionEnabled {
		return
	}
	store := workerruntime.NewPostgresStore(i.MaintenanceDB)
	workers.start("worker_attempt_retention", func(ctx context.Context) {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		workerruntime.RunAttemptRetention(ctx, ticker.C, store.PruneSupersededAttempts, func(batch workerruntime.AttemptRetentionBatch, err error) {
			if err != nil {
				i.Logger.Error(ctx, "worker attempt retention batch failed", map[string]any{"event": "worker_attempt_retention_failed"})
			} else if batch.Deleted > 0 {
				i.Logger.Info(ctx, "old worker attempts removed", map[string]any{
					"event": "worker_attempt_retention_pruned", "scanned": batch.Scanned, "deleted": batch.Deleted,
				})
			}
		})
	})
}

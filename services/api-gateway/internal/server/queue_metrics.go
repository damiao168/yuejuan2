package server

import (
	"context"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/safego"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const queueMetricsPeriod = 30 * time.Second
const queueMetricsTimeout = 3 * time.Second

func (i *Infrastructure) startQueueMetrics() {
	store := workerruntime.NewPostgresStore(i.MaintenanceDB)
	ctx, cancel := context.WithCancel(db.WithTenantMaintenance(context.Background()))
	done := safego.Go(ctx, i.reportBackgroundPanic, "worker_queue_metrics", func(ctx context.Context) error {
		timer := time.NewTimer(0)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-timer.C:
				sampleCtx, cancelSample := context.WithTimeout(ctx, queueMetricsTimeout)
				sample, err := store.ReadOperationalMetrics(sampleCtx)
				cancelSample()
				if err == nil {
					i.Metrics.SetWorkerQueueSnapshot(sample)
				} else if ctx.Err() == nil {
					// 保留最近一次成功采样，告警用时间戳区分过期数据与无积压。
					i.Logger.Warn(ctx, "worker queue metrics sample failed", map[string]any{
						"event": "worker_queue_metrics_failed", "error": err.Error(),
					})
				}
				timer.Reset(queueMetricsPeriod)
			}
		}
	})
	i.cleanup = append(i.cleanup, func() error {
		cancel()
		select {
		case <-done:
			return nil
		case <-time.After(queueMetricsTimeout + time.Second):
			return context.DeadlineExceeded
		}
	})
}

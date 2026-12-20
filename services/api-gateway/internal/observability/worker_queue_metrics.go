package observability

import (
	"sync/atomic"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/prometheus/client_golang/prometheus"
)

var (
	workerQueueDepthDesc = prometheus.NewDesc("edugrade_worker_queue_depth",
		"Tasks grouped by queue and current status.", []string{"queue", "status"}, nil)
	workerQueueOldestDesc = prometheus.NewDesc("edugrade_worker_oldest_queued_seconds",
		"Time since the oldest eligible task in the queue became ready.", []string{"queue"}, nil)
	workerStaleHeartbeatDesc = prometheus.NewDesc("edugrade_worker_stale_heartbeats",
		"Worker instances with at least one task whose lease has not been refreshed in two minutes.",
		[]string{"service"}, nil)
	workerQueueSnapshotDesc = prometheus.NewDesc("edugrade_worker_queue_snapshot_timestamp_seconds",
		"Unix time when the latest successful queue sample began.", nil, nil)
)

type workerQueueMetrics struct {
	snapshot atomic.Pointer[workerruntime.OperationalMetrics]
}

// SetWorkerQueueSnapshot 原子替换整份快照。调用方发布后不再修改切片，指标抓取不会占用数据库连接。
func (r *Registry) SetWorkerQueueSnapshot(sample workerruntime.OperationalMetrics) {
	r.workerQueues.snapshot.Store(&sample)
}

func (m *workerQueueMetrics) Describe(ch chan<- *prometheus.Desc) {
	ch <- workerQueueDepthDesc
	ch <- workerQueueOldestDesc
	ch <- workerStaleHeartbeatDesc
	ch <- workerQueueSnapshotDesc
}

func (m *workerQueueMetrics) Collect(ch chan<- prometheus.Metric) {
	sample := m.snapshot.Load()
	if sample == nil {
		return
	}
	for _, queue := range sample.Queues {
		ch <- prometheus.MustNewConstMetric(workerQueueDepthDesc, prometheus.GaugeValue, float64(queue.Queued), queue.Queue, workerruntime.StatusQueued)
		ch <- prometheus.MustNewConstMetric(workerQueueDepthDesc, prometheus.GaugeValue, float64(queue.Leased), queue.Queue, workerruntime.StatusLeased)
		ch <- prometheus.MustNewConstMetric(workerQueueDepthDesc, prometheus.GaugeValue, float64(queue.Running), queue.Queue, workerruntime.StatusRunning)
		ch <- prometheus.MustNewConstMetric(workerQueueDepthDesc, prometheus.GaugeValue, float64(queue.DeadLetter), queue.Queue, workerruntime.StatusDeadLetter)
		ch <- prometheus.MustNewConstMetric(workerQueueOldestDesc, prometheus.GaugeValue, queue.OldestReadyAge, queue.Queue)
	}
	for _, worker := range sample.Heartbeats {
		ch <- prometheus.MustNewConstMetric(workerStaleHeartbeatDesc, prometheus.GaugeValue, float64(worker.Stale), worker.Service)
	}
	ch <- prometheus.MustNewConstMetric(workerQueueSnapshotDesc, prometheus.GaugeValue, float64(sample.CollectedAt.Unix()))
}

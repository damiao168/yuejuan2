package observability

import (
	"sync/atomic"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/modelprovider"
	"github.com/prometheus/client_golang/prometheus"
)

type DatabaseStats struct {
	OpenConnections int
	InUse           int
	Idle            int
	WaitCount       int64
	WaitDuration    time.Duration
}

var (
	databaseConnectionsDesc = prometheus.NewDesc("edugrade_postgres_connections", "", []string{"state"}, nil)
	databaseWaitCountDesc   = prometheus.NewDesc("edugrade_postgres_connection_wait_total", "", nil, nil)
	databaseWaitSecondsDesc = prometheus.NewDesc("edugrade_postgres_connection_wait_seconds_total", "", nil, nil)
	authLimiterDegradedDesc = prometheus.NewDesc("edugrade_auth_rate_limiter_degraded",
		"Whether distributed authentication rate limiting is degraded.", nil, nil)
	modelCircuitOpenDesc = prometheus.NewDesc("edugrade_model_provider_circuits_open",
		"External provider circuits cooling down or running a recovery probe.", nil, nil)
	modelCircuitOpenedDesc = prometheus.NewDesc("edugrade_model_provider_circuit_opened_total",
		"External provider circuit openings, including failed recovery probes.", nil, nil)
	modelCircuitRejectedDesc = prometheus.NewDesc("edugrade_model_provider_circuit_rejected_total",
		"Model generations blocked by an external provider circuit.", nil, nil)
	modelCircuitUntrackedDesc = prometheus.NewDesc("edugrade_model_provider_circuit_untracked_total",
		"Model generations admitted without circuit tracking because capacity was exhausted.", nil, nil)
)

type providerMetrics struct {
	database atomic.Pointer[func() DatabaseStats]
	auth     atomic.Pointer[func() bool]
}

// SetDatabaseStats 设置连接池快照的读取回调，nil 时省略连接池相关指标。
func (r *Registry) SetDatabaseStats(provider func() DatabaseStats) {
	r.providers.database.Store(&provider)
}

// SetAuthRateLimiterDegraded 设置降级状态的读取回调，nil 时抓取值为零。
func (r *Registry) SetAuthRateLimiterDegraded(provider func() bool) {
	r.providers.auth.Store(&provider)
}

func (m *providerMetrics) Describe(ch chan<- *prometheus.Desc) {
	ch <- databaseConnectionsDesc
	ch <- databaseWaitCountDesc
	ch <- databaseWaitSecondsDesc
	ch <- authLimiterDegradedDesc
	ch <- modelCircuitOpenDesc
	ch <- modelCircuitOpenedDesc
	ch <- modelCircuitRejectedDesc
	ch <- modelCircuitUntrackedDesc
}

func (m *providerMetrics) Collect(ch chan<- prometheus.Metric) {
	database, auth := m.database.Load(), m.auth.Load()
	// 每次抓取只读一次连接池快照。回调可能较慢，也可以重入指标层，因此不在业务记录路径上加锁。
	if database != nil && *database != nil {
		stats := (*database)()
		ch <- prometheus.MustNewConstMetric(databaseConnectionsDesc, prometheus.GaugeValue, float64(stats.OpenConnections), "open")
		ch <- prometheus.MustNewConstMetric(databaseConnectionsDesc, prometheus.GaugeValue, float64(stats.InUse), "in_use")
		ch <- prometheus.MustNewConstMetric(databaseConnectionsDesc, prometheus.GaugeValue, float64(stats.Idle), "idle")
		ch <- prometheus.MustNewConstMetric(databaseWaitCountDesc, prometheus.CounterValue, float64(stats.WaitCount))
		ch <- prometheus.MustNewConstMetric(databaseWaitSecondsDesc, prometheus.CounterValue, stats.WaitDuration.Seconds())
	}
	var degraded float64
	if auth != nil && *auth != nil && (*auth)() {
		degraded = 1
	}
	ch <- prometheus.MustNewConstMetric(authLimiterDegradedDesc, prometheus.GaugeValue, degraded)
	circuit := modelprovider.GenerationCircuit.Snapshot()
	ch <- prometheus.MustNewConstMetric(modelCircuitOpenDesc, prometheus.GaugeValue, float64(circuit.Open))
	ch <- prometheus.MustNewConstMetric(modelCircuitOpenedDesc, prometheus.CounterValue, float64(circuit.Opened))
	ch <- prometheus.MustNewConstMetric(modelCircuitRejectedDesc, prometheus.CounterValue, float64(circuit.Rejected))
	ch <- prometheus.MustNewConstMetric(modelCircuitUntrackedDesc, prometheus.CounterValue, float64(circuit.Untracked))
}

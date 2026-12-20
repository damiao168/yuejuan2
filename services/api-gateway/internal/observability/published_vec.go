package observability

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
)

// Prometheus 的 Vec.Collect 在向通道发送时持有标签表读锁。慢抓取会挡住首次出现的标签，
// 并让排在写锁后的已有标签也等待。这里仍由原向量创建、去重和更新指标，抓取只遍历引用。
// 业务指标随网关存活，不删除或重置序列。抓取途中新增的序列最迟在下一轮可见。
type publishedVec[T any] struct {
	source interface {
		prometheus.Collector
		WithLabelValues(...string) T
	}
	series sync.Map
}

func newCounterVec(opts prometheus.CounterOpts, labels []string) *publishedVec[prometheus.Counter] {
	return &publishedVec[prometheus.Counter]{source: prometheus.NewCounterVec(opts, labels)}
}

func newHistogramVec(opts prometheus.HistogramOpts, labels []string) *publishedVec[prometheus.Observer] {
	return &publishedVec[prometheus.Observer]{source: prometheus.NewHistogramVec(opts, labels)}
}

func (v *publishedVec[T]) WithLabelValues(labels ...string) T {
	metric := v.source.WithLabelValues(labels...)
	v.series.LoadOrStore(metric, struct{}{})
	return metric
}

func (v *publishedVec[T]) Describe(ch chan<- *prometheus.Desc) {
	v.source.Describe(ch)
}

func (v *publishedVec[T]) Collect(ch chan<- prometheus.Metric) {
	// 两个构造函数返回的序列分别是 *counter 和 *histogram，同一组标签始终引用同一指标。
	v.series.Range(func(key, _ any) bool {
		ch <- key.(prometheus.Metric)
		return true
	})
}

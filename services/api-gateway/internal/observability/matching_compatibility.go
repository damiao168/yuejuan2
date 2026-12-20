package observability

import (
	"slices"

	"github.com/prometheus/client_golang/prometheus"
)

var legacyMatchingOperations = [...]string{"queue", "split", "merge"}

func newLegacyMatchingCounter() *publishedVec[prometheus.Counter] {
	counter := newCounterVec(prometheus.CounterOpts{
		Name: "edugrade_capture_matching_legacy_requests_total",
		Help: "Capture matching requests using the legacy full response, by operation and store outcome.",
	}, []string{"operation", "outcome"})
	// 提前导出零值，便于区分未发生调用和抓取不到新版指标。
	for _, operation := range legacyMatchingOperations {
		counter.WithLabelValues(operation, "success")
		counter.WithLabelValues(operation, "error")
	}
	return counter
}

// ObserveLegacyMatching 只接收固定操作名，请求参数和资源标识不能成为指标标签。
func (r *Registry) ObserveLegacyMatching(operation string, success bool) {
	if r == nil || !slices.Contains(legacyMatchingOperations[:], operation) {
		return
	}
	outcome := "error"
	if success {
		outcome = "success"
	}
	r.legacyMatching.WithLabelValues(operation, outcome).Inc()
}

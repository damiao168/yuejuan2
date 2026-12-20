package observability

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func BenchmarkRegistryObserveDuringScrape(b *testing.B) {
	for _, scrape := range []bool{false, true} {
		b.Run(fmt.Sprintf("scrape=%t", scrape), func(b *testing.B) {
			registry := NewRegistry()
			routes := make([]string, 256)
			for i := range routes {
				routes[i] = fmt.Sprintf("GET /benchmark-%d/{id}", i)
				registry.ObserveRequest(http.MethodGet, routes[i], http.StatusOK, time.Millisecond)
			}
			operations := [...]string{"select", "insert", "update", "delete", "with"}
			for _, operation := range operations {
				registry.ObserveDatabaseQuery(operation, "ok", time.Millisecond, false)
			}
			var stop, stopped chan struct{}
			if scrape {
				stop, stopped = make(chan struct{}), make(chan struct{})
				go func() {
					defer close(stopped)
					ticker := time.NewTicker(10 * time.Millisecond)
					defer ticker.Stop()
					request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
					for {
						select {
						case <-stop:
							return
						case <-ticker.C:
							registry.ServeHTTP(httptest.NewRecorder(), request)
						}
					}
				}()
			}
			var workers atomic.Uint64
			var samplesMu sync.Mutex
			var samples []time.Duration
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				var workerSamples []time.Duration
				index := int(workers.Add(1))
				for pb.Next() {
					// 每 16 次采样一次，避免计时和分位数汇总主导热点路径。
					var started time.Time
					if index%16 == 0 {
						started = time.Now()
					}
					if index%5 == 0 {
						registry.ObserveRequest(http.MethodGet, routes[index%len(routes)], http.StatusOK, time.Millisecond)
					} else {
						registry.ObserveDatabaseQuery(operations[(index/5)%len(operations)], "ok", time.Millisecond, false)
					}
					if !started.IsZero() {
						workerSamples = append(workerSamples, time.Since(started))
					}
					index++
				}
				samplesMu.Lock()
				samples = append(samples, workerSamples...)
				samplesMu.Unlock()
			})
			b.StopTimer()
			if scrape {
				close(stop)
				<-stopped
			}
			if len(samples) > 0 {
				slices.Sort(samples)
				b.ReportMetric(float64(samples[(len(samples)-1)*99/100].Nanoseconds()), "p99-ns/record")
			}
		})
	}
}

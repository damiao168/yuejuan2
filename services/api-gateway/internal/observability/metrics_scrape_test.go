package observability

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func TestScrapeBackpressureDoesNotBlockNewBusinessSeries(t *testing.T) {
	for _, target := range []string{"requests", "errors", "outcomes", "durations", "dbQueries", "dbSlow"} {
		t.Run(target, func(t *testing.T) {
			registry := NewRegistry()
			collectors := map[string]prometheus.Collector{
				"requests": registry.requests, "errors": registry.errors, "outcomes": registry.outcomes,
				"durations": registry.durations, "dbQueries": registry.dbQueries, "dbSlow": registry.dbSlow,
			}
			record := func(route, operation string) {
				registry.observeRequest(http.MethodGet, route, http.StatusConflict, time.Millisecond, "forbidden", "rejected")
				registry.ObserveDatabaseQuery(operation, "ok", time.Millisecond, true)
			}
			record("GET /one", "select")
			record("GET /two", "update")

			// 只接收第一条，第二条必然等待读取。业务首次出现的新标签必须能在抓取恢复前登记。
			stream := make(chan prometheus.Metric)
			go func() {
				defer close(stream)
				collectors[target].Collect(stream)
			}()
			if _, ok := <-stream; !ok {
				t.Fatal("collector did not expose the seeded series")
			}
			const writers = 8
			var group sync.WaitGroup
			for range writers {
				group.Go(func() {
					record("GET /three", "insert")
					record("GET /one", "select")
				})
			}
			written := make(chan struct{})
			go func() {
				group.Wait()
				close(written)
			}()
			select {
			case <-written:
			case <-time.After(2 * time.Second):
				t.Error("business recording waited for the blocked scrape")
			}
			for range stream {
			}
			<-written

			// 抓取期间新增的序列最迟在下一次抓取可见。并发首次登记不能丢失或重复计数。
			response := httptest.NewRecorder()
			registry.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
			if response.Code != http.StatusOK {
				t.Fatalf("next scrape returned %d: %s", response.Code, response.Body)
			}
			for _, expected := range []string{
				`edugrade_http_requests_total{method="GET",route="GET /three",status="409"} 8`,
				`edugrade_http_requests_total{method="GET",route="GET /one",status="409"} 9`,
				`edugrade_http_errors_total{error_code="forbidden",method="GET",route="GET /three"} 8`,
				`edugrade_operation_outcomes_total{method="GET",outcome="rejected",route="GET /three"} 8`,
				`edugrade_http_request_duration_seconds_count{method="GET",route="GET /three"} 8`,
				`edugrade_postgres_query_duration_seconds_count{operation="insert",outcome="ok"} 8`,
				`edugrade_postgres_slow_queries_total{operation="insert"} 8`,
			} {
				if strings.Count(response.Body.String(), expected+"\n") != 1 {
					t.Errorf("missing or duplicated metric: %s", expected)
				}
			}
		})
	}
}

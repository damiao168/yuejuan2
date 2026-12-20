package observability

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRegistryCollectsOneDatabaseSnapshotAndAllowsProviderReentry(t *testing.T) {
	registry := NewRegistry()
	var calls []string
	registry.SetDatabaseStats(func() DatabaseStats {
		calls = append(calls, "database")
		// 模拟抓取期间替换回调并记录业务指标，采集器仍须完成当前抓取。
		registry.SetAuthRateLimiterDegraded(nil)
		registry.ObserveDatabaseQuery("select", "ok", time.Millisecond, false)
		return DatabaseStats{OpenConnections: 3, InUse: 1, Idle: 2, WaitCount: 7, WaitDuration: 250 * time.Millisecond}
	})
	registry.SetAuthRateLimiterDegraded(func() bool {
		calls = append(calls, "auth")
		return true
	})
	registry.ObserveRLSContextSwitch()
	registry.ObserveRLSContextSwitch()

	done := make(chan string, 1)
	go func() {
		recorder := httptest.NewRecorder()
		registry.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		done <- recorder.Body.String()
	}()
	var body string
	select {
	case body = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("scrape blocked during callback reentry")
	}
	if got := strings.Join(calls, ","); got != "database,auth" {
		t.Fatalf("provider order=%q want database,auth", got)
	}
	for _, expected := range []string{
		`edugrade_postgres_connections{state="open"} 3`,
		`edugrade_postgres_connections{state="in_use"} 1`,
		`edugrade_postgres_connections{state="idle"} 2`,
		"# TYPE edugrade_postgres_connection_wait_total counter",
		"edugrade_postgres_connection_wait_total 7",
		"edugrade_postgres_connection_wait_seconds_total 0.25",
		"edugrade_db_rls_context_switches_total 2",
		"edugrade_auth_rate_limiter_degraded 1",
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("provider metrics missing %q", expected)
		}
	}
}

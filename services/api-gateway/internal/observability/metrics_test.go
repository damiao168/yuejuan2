package observability

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

func TestRegistryExportsBoundedGoroutinePanicLabels(t *testing.T) {
	registry := NewRegistry()
	for _, label := range []string{"gateway_metrics_serve", "sse_heartbeat", "worker_queue_metrics", "private-input-id"} {
		registry.ObserveGoroutinePanic(label)
	}
	recorder := httptest.NewRecorder()
	registry.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := recorder.Body.String()
	for _, label := range []string{"gateway_metrics_serve", "sse_heartbeat", "worker_queue_metrics", "other"} {
		if !strings.Contains(body, fmt.Sprintf(`edugrade_goroutine_panics_total{worker=%q} 1`, label)) {
			t.Fatalf("missing bounded panic counter for %s", label)
		}
	}
	if strings.Contains(body, "private-input-id") {
		t.Fatal("an arbitrary panic label was exported")
	}
}

func TestRegistryExportsBoundedRouteMetrics(t *testing.T) {
	registry := NewRegistry()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /items/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	handler := registry.Middleware()(mux)
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/items/secret-student-id", nil))

	recorder := httptest.NewRecorder()
	registry.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := recorder.Body.String()
	if !strings.Contains(body, `route="GET /items/{id}"`) || strings.Contains(body, "secret-student-id") {
		t.Fatalf("metrics must use the matched route pattern without resource identifiers: %s", body)
	}
	if !strings.Contains(body, "edugrade_http_request_duration_seconds_bucket") {
		t.Fatalf("duration histogram missing: %s", body)
	}
}

func TestRegistryExportsErrorCodesAndRecoveryOutcomes(t *testing.T) {
	registry := NewRegistry()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /callbacks/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-EduGrade-Error-Code", "worker_task_lease_mismatch")
		w.WriteHeader(http.StatusConflict)
	})
	mux.HandleFunc("GET /commands/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-EduGrade-Operation-Outcome", "succeeded")
		w.WriteHeader(http.StatusOK)
	})
	handler := registry.Middleware()(mux)
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/callbacks/private-task", nil))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/commands/private-command", nil))

	recorder := httptest.NewRecorder()
	registry.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := recorder.Body.String()
	if !strings.Contains(body, `edugrade_http_errors_total{error_code="worker_task_lease_mismatch",method="POST",route="POST /callbacks/{id}"} 1`) {
		t.Fatalf("lease rejection counter missing: %s", body)
	}
	if !strings.Contains(body, `edugrade_operation_outcomes_total{method="GET",outcome="succeeded",route="GET /commands/{id}"} 1`) {
		t.Fatalf("command recovery outcome counter missing: %s", body)
	}
	if strings.Contains(body, "private-task") || strings.Contains(body, "private-command") {
		t.Fatalf("metrics must not contain resource identifiers: %s", body)
	}
}

func TestRegistryCollapsesUnknownResponseDiagnostics(t *testing.T) {
	registry := NewRegistry()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /items/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(httpx.ErrorCodeHeader, "paper_import_"+r.PathValue("id"))
		w.Header().Set(httpx.OperationOutcomeHeader, r.PathValue("id"))
		w.WriteHeader(http.StatusConflict)
	})
	handler := registry.Middleware()(mux)
	for i := 0; i < 100; i++ {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, fmt.Sprintf("/items/private-%d", i), nil))
	}
	recorder := httptest.NewRecorder()
	registry.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := recorder.Body.String()
	for _, expected := range []string{
		`edugrade_http_errors_total{error_code="other",method="GET",route="GET /items/{id}"} 100`,
		`edugrade_operation_outcomes_total{method="GET",outcome="other",route="GET /items/{id}"} 100`,
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("diagnostic fallback missing %q", expected)
		}
	}
	if strings.Contains(body, "private-") {
		t.Fatal("raw diagnostic escaped into metrics")
	}
}

func TestRegistryExportsStandardRuntimeAndIsolatesApplicationMetrics(t *testing.T) {
	busy := NewRegistry()
	idle := NewRegistry()
	busy.ObserveRequest(http.MethodGet, "GET /items/{id}", http.StatusOK, 5*time.Millisecond)
	busyRecorder := httptest.NewRecorder()
	busy.ServeHTTP(busyRecorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	idleRecorder := httptest.NewRecorder()
	idle.ServeHTTP(idleRecorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if busyRecorder.Code != http.StatusOK || idleRecorder.Code != http.StatusOK {
		t.Fatalf("scrape statuses: busy %d, idle %d", busyRecorder.Code, idleRecorder.Code)
	}
	for _, expected := range []string{
		"go_goroutines ", "go_memstats_heap_alloc_bytes ", "go_gc_duration_seconds_count ",
		`edugrade_http_request_duration_seconds_bucket{method="GET",route="GET /items/{id}",le="0.005"} 1`,
		`edugrade_http_request_duration_seconds_bucket{method="GET",route="GET /items/{id}",le="+Inf"} 1`,
		`edugrade_http_request_duration_seconds_sum{method="GET",route="GET /items/{id}"} 0.005`,
	} {
		if !strings.Contains(busyRecorder.Body.String(), expected) {
			t.Errorf("scrape missing %q", expected)
		}
	}
	if runtime.GOOS == "linux" {
		for _, name := range []string{"process_resident_memory_bytes", "process_open_fds"} {
			if !strings.Contains(busyRecorder.Body.String(), "\n"+name+" ") {
				t.Errorf("Linux process metric %s missing", name)
			}
		}
	}
	if strings.Contains(idleRecorder.Body.String(), "GET /items/{id}") {
		t.Fatal("application metrics shared between registries")
	}
}

func TestRegistryExportsAuthRateLimiterDegradedGauge(t *testing.T) {
	registry := NewRegistry()
	degraded := true
	registry.SetAuthRateLimiterDegraded(func() bool { return degraded })
	recorder := httptest.NewRecorder()
	registry.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(recorder.Body.String(), "edugrade_auth_rate_limiter_degraded 1") {
		t.Fatalf("degraded gauge missing: %s", recorder.Body.String())
	}
}

func TestRegistryManagedModelProbeLabelsAreBounded(t *testing.T) {
	registry := NewRegistry()
	registry.ObserveManagedModelProbe("quick", "deepseek", "provider_timeout", "connect", false)
	registry.ObserveManagedModelProbe("models", "https://secret.example/key", "secret-error", "secret-stage", false)
	registry.ObserveManagedModelProbe("quick", "deepseek", "should-be-ignored", "", true)

	recorder := httptest.NewRecorder()
	registry.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := recorder.Body.String()
	for _, expected := range []string{
		`edugrade_managed_model_probes_total{error_code="provider_timeout",failure_stage="connect",operation="quick",provider="deepseek"} 1`,
		`edugrade_managed_model_probes_total{error_code="other",failure_stage="none",operation="models",provider="other"} 1`,
		`edugrade_managed_model_probes_total{error_code="none",failure_stage="none",operation="quick",provider="deepseek"} 1`,
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("managed model probe counter missing %q: %s", expected, body)
		}
	}
	if strings.Contains(body, "secret.example") || strings.Contains(body, "secret-error") || strings.Contains(body, "secret-stage") {
		t.Fatalf("unbounded provider or diagnostic leaked into metrics: %s", body)
	}
}

func TestRegistryAIGradingVersionLabelsAreBoundedAndZeroVisible(t *testing.T) {
	registry := NewRegistry()
	registry.ObserveAIGradingRequest("v1", true)
	registry.ObserveAIGradingRequest("v2", false)
	registry.ObserveAIGradingRequest("v3", true)
	registry.ObserveAIGradingRequest("model-with-private-id", false)

	recorder := httptest.NewRecorder()
	registry.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := recorder.Body.String()
	for _, expected := range []string{
		`edugrade_ai_grading_requests_total{ai_contract_version="v1",outcome="success"} 1`,
		`edugrade_ai_grading_requests_total{ai_contract_version="v1",outcome="error"} 0`,
		`edugrade_ai_grading_requests_total{ai_contract_version="v2",outcome="success"} 0`,
		`edugrade_ai_grading_requests_total{ai_contract_version="v2",outcome="error"} 1`,
		`edugrade_ai_grading_requests_total{ai_contract_version="v3",outcome="success"} 1`,
		`edugrade_ai_grading_requests_total{ai_contract_version="v3",outcome="error"} 0`,
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("AI grading version counter missing %q: %s", expected, body)
		}
	}
	if strings.Contains(body, "model-with-private-id") {
		t.Fatal("unbounded version label leaked into metrics")
	}
}

func TestLegacyMatchingMetricsExportFixedLabelsAndZeroCounts(t *testing.T) {
	registry := NewRegistry()
	registry.ObserveLegacyMatching("queue", true)
	registry.ObserveLegacyMatching("merge", false)
	registry.ObserveLegacyMatching("synthetic-unknown-operation", true)

	scrape := httptest.NewRecorder()
	registry.ServeHTTP(scrape, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := scrape.Body.String()
	const metric = "edugrade_capture_matching_legacy_requests_total"
	for _, sample := range []string{
		`{operation="queue",outcome="success"} 1`,
		`{operation="queue",outcome="error"} 0`,
		`{operation="split",outcome="success"} 0`,
		`{operation="split",outcome="error"} 0`,
		`{operation="merge",outcome="success"} 0`,
		`{operation="merge",outcome="error"} 1`,
	} {
		if !strings.Contains(body, metric+sample+"\n") {
			t.Fatalf("missing metric sample %s%s", metric, sample)
		}
	}
	if strings.Count(body, metric+"{") != 6 {
		t.Fatal("legacy matching metrics exported unexpected labels")
	}
}

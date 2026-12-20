package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/observability"
)

func TestMetricsListenerIsSeparateAndSharesApplicationCounters(t *testing.T) {
	cfg := testConfig()
	registry := observability.NewRegistry()
	registry.SetDatabaseStats(func() observability.DatabaseStats { return observability.DatabaseStats{OpenConnections: 7} })
	registry.ObserveDatabaseQuery("select", "ok", time.Millisecond, false)
	modules := NewApplicationModules(ApplicationDependencies{Config: cfg, ObjectStore: files.NewMemoryObjectStorage()}, NewMemoryApplicationStores())
	api := NewRouterComplete(RouterDependencies{Config: cfg, Logger: logger.New(io.Discard, "error"), Modules: modules, Metrics: registry})
	// HTTP 和可选内部 TLS 共用业务 handler；二者均不能再导出全局指标。
	for _, apiServer := range []*httptest.Server{httptest.NewServer(api), httptest.NewTLSServer(api)} {
		t.Cleanup(apiServer.Close)
		for _, path := range []string{"/metrics", "/metrics?probe=1"} {
			response, err := apiServer.Client().Get(apiServer.URL + path)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(response.Body)
			response.Body.Close()
			if response.StatusCode != http.StatusNotFound || strings.Contains(string(body), "edugrade_http_requests_total") {
				t.Fatalf("API exposed metrics: %d %s", response.StatusCode, body)
			}
		}
	}
	api.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/health/live", nil))
	metrics := NewMetricsHandler(registry)
	response := httptest.NewRecorder()
	metrics.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Fatalf("invalid metrics response: %d %s", response.Code, response.Body.String())
	}
	for _, expected := range []string{`route="GET /health/live"`, `edugrade_postgres_connections{state="open"} 7`, `edugrade_postgres_query_duration_seconds_count{operation="select",outcome="ok"} 1`} {
		if !strings.Contains(response.Body.String(), expected) {
			t.Errorf("shared registry missing %s: %s", expected, response.Body.String())
		}
	}
	if strings.Contains(response.Body.String(), `route="GET /metrics"`) {
		t.Fatal("metrics scrapes must not count themselves as business requests")
	}
	for _, tc := range []struct{ method, path string }{{http.MethodGet, "/api/v1/system/status"}, {http.MethodGet, "/health/ready"}, {http.MethodPost, "/metrics"}} {
		response := httptest.NewRecorder()
		metrics.ServeHTTP(response, httptest.NewRequest(tc.method, tc.path, nil))
		if response.Code != http.StatusNotFound && response.Code != http.StatusMethodNotAllowed {
			t.Errorf("metrics listener accepted %s %s: %d", tc.method, tc.path, response.Code)
		}
	}
}

func TestSystemStatusReportsDedicatedMetricsListener(t *testing.T) {
	for _, port := range []int{0, 9091} {
		cfg := testConfig()
		cfg.Service.MetricsPort = port
		stores := NewMemoryApplicationStores()
		stores.Identity.Auth = testAuthStore(t)
		router := NewRouterWithApplicationStores(cfg, logger.New(io.Discard, "error"), nil, files.NewMemoryObjectStorage(), stores)
		request := httptest.NewRequest(http.MethodGet, "/api/v1/system/status", nil)
		request.Header.Set("Authorization", "Bearer "+serverLogin(t, router))
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		var body struct {
			Observability struct {
				Endpoint string `json:"metrics_endpoint"`
				Enabled  bool   `json:"metrics_enabled"`
				Listener string `json:"metrics_listener"`
			} `json:"observability"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != http.StatusOK {
			t.Fatalf("system status: %d %s %v", response.Code, response.Body.String(), err)
		}
		wantEndpoint := ""
		if port > 0 {
			wantEndpoint = "/metrics"
		}
		if body.Observability.Enabled != (port > 0) || body.Observability.Listener != "dedicated" || body.Observability.Endpoint != wantEndpoint {
			t.Fatalf("system status advertised wrong metrics access: %#v", body.Observability)
		}
	}
}

func TestLegacyMatchingMetricsUseSharedRegistry(t *testing.T) {
	cfg := testConfig()
	registry := observability.NewRegistry()
	stores := NewMemoryApplicationStores()
	stores.Identity.Auth = testAuthStoreWithPermissions(t, []string{"capture:manage"})
	batch, err := stores.Capture.Capture.CreateBatch(t.Context(), "tenant-1", "synthetic-exam", "user-1", capture.CreateBatchInput{
		Name: "Synthetic matching metrics", SourceType: "web_upload",
	})
	if err != nil {
		t.Fatal(err)
	}
	modules := NewApplicationModules(ApplicationDependencies{Config: cfg, ObjectStore: files.NewMemoryObjectStorage(), Metrics: registry}, stores)
	api := NewRouterComplete(RouterDependencies{Config: cfg, Logger: logger.New(io.Discard, "error"), Modules: modules, Metrics: registry})
	path := "/api/v1/capture-batches/" + batch.ID + "/matching-queue"
	unauthorized := httptest.NewRecorder()
	api.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, path, nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous legacy matching returned %d, want 401", unauthorized.Code)
	}
	token := serverLogin(t, api)
	for _, query := range []string{"?view=submissions", "?view=synthetic-unknown-view"} {
		r := httptest.NewRequest(http.MethodGet, path+query, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		api.ServeHTTP(response, r)
		if response.Code != http.StatusOK {
			t.Fatalf("matching %s returned %d: %s", query, response.Code, response.Body)
		}
	}
	scrape := httptest.NewRecorder()
	NewMetricsHandler(registry).ServeHTTP(scrape, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(scrape.Body.String(), `edugrade_capture_matching_legacy_requests_total{operation="queue",outcome="success"} 1`+"\n") {
		t.Fatal("metrics listener did not record exactly one authorized legacy queue request")
	}
}

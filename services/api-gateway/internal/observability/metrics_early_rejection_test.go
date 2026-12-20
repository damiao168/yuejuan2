package observability

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/middleware"
)

// 指标层位于 CORS/CSRF 外；提前拒绝尚无 Pattern，私有路径和任意方法不能成为标签。
func TestEarlyRejectionMetricsDoNotRetainClientPathsOrMethods(t *testing.T) {
	registry := NewRegistry()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	handler := middleware.Chain(mux, registry.Middleware(), middleware.CORS([]string{"https://allowed.invalid"}, nil, nil), middleware.BrowserCSRF("session"))
	for i := 0; i < 100; i++ {
		for _, method := range []string{http.MethodOptions, http.MethodPost, fmt.Sprintf("CUSTOM%d", i)} {
			req := httptest.NewRequest(method, fmt.Sprintf("/private-student-%d", i), nil)
			req.Header.Set("Origin", "https://untrusted.invalid")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			wantStatus := http.StatusForbidden
			if method != http.MethodOptions && method != http.MethodPost {
				// 未知方法由路由 fallback 拒绝；方法仍来自客户端，须收敛标签。
				wantStatus = http.StatusNotFound
			}
			if rec.Code != wantStatus {
				t.Fatalf("expected rejection %d, got %d", wantStatus, rec.Code)
			}
		}
	}
	rec := httptest.NewRecorder()
	registry.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if strings.Contains(rec.Body.String(), "private-student-") || strings.Contains(rec.Body.String(), "CUSTOM") {
		t.Fatal("client identifiers leaked into metric labels")
	}
	for prefix, expected := range map[string]int{
		"\nedugrade_http_requests_total{":                 3,
		"\nedugrade_http_request_duration_seconds_count{": 3,
		"\nedugrade_http_errors_total{":                   2,
	} {
		if got := strings.Count(rec.Body.String(), prefix); got != expected {
			t.Errorf("%s series=%d, want %d", strings.TrimSpace(prefix), got, expected)
		}
	}
}

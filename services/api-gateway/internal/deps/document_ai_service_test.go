package deps

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/config"
)

func TestAIServiceCheckersVerifyReadinessIdentity(t *testing.T) {
	for _, role := range []struct {
		name, identity, wrongIdentity string
		checker                       func(string) Checker
	}{
		{"document_ai_service", "document-ai-service", "grading-agent", NewDocumentAIServiceChecker},
		{"ai_service", "grading-agent", "document-ai-service", func(url string) Checker {
			return NewAIServiceChecker(config.AIServiceConfig{Enabled: true, URL: url}, "test")
		}},
	} {
		t.Run(role.name, func(t *testing.T) {
			ready := fmt.Sprintf(`{"service":%q,"status":"ready","model_runtime":"available"}`, role.identity)
			notReady := fmt.Sprintf(`{"service":%q,"status":"not_ready"}`, role.identity)
			for _, tc := range []struct {
				name, body string
				status     int
				wantReady  bool
			}{
				{"ready", ready, http.StatusOK, true},
				{"wrong service is ready", fmt.Sprintf(`{"service":%q,"status":"ready"}`, role.wrongIdentity), http.StatusOK, false},
				{"unavailable", notReady, http.StatusServiceUnavailable, false},
				{"positive HTTP status with not-ready body", notReady, http.StatusOK, false},
				{"liveness response served as readiness", fmt.Sprintf(`{"service":%q,"status":"healthy"}`, role.identity), http.StatusOK, false},
				{"missing service identity", `{"status":"ready"}`, http.StatusOK, false},
				{"missing status", fmt.Sprintf(`{"service":%q}`, role.identity), http.StatusOK, false},
				{"truncated JSON", ready[:len(ready)-1], http.StatusOK, false},
				{"multiple JSON values", ready + " {}", http.StatusOK, false},
				{"body exceeds limit", ready + strings.Repeat(" ", maxAIServiceReadinessBytes), http.StatusOK, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.URL.Path != "/ready" || r.Method != http.MethodGet {
							t.Errorf("unexpected probe %s %s", r.Method, r.URL.Path)
						}
						w.WriteHeader(tc.status)
						_, _ = io.WriteString(w, tc.body)
					}))
					defer agent.Close()
					checker := role.checker(agent.URL + "/")
					if checker.Name() != role.name || requiredForReadiness(checker) {
						t.Fatal("AI probe must report separately as an optional capability")
					}
					if err := checker.Check(t.Context()); (err == nil) != tc.wantReady {
						t.Fatalf("readiness error = %v, want ready = %t", err, tc.wantReady)
					}
				})
			}
		})
	}
}

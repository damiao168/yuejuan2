package server

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/observability"
	"edugrade-enterprise/services/api-gateway/internal/safego"
)

func TestBackgroundPanicClosesDoneAndReportsMetrics(t *testing.T) {
	var log bytes.Buffer
	infra := &Infrastructure{Metrics: observability.NewRegistry(), Logger: logger.New(&log, "error")}
	done := safego.Go(t.Context(), infra.reportBackgroundPanic, "paper_parse", func(context.Context) error { panic("synthetic-private-data") })
	if err := <-done; !errors.Is(err, safego.ErrPanic) {
		t.Fatalf("background panic result: %v", err)
	}
	if _, open := <-done; open {
		t.Fatal("background completion channel was left open")
	}
	if got := log.String(); !strings.Contains(got, "goroutine_panic") || !strings.Contains(got, "paper_parse") || strings.Contains(got, "synthetic-private-data") {
		t.Fatalf("unexpected panic log: %s", got)
	}
	w := httptest.NewRecorder()
	infra.Metrics.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(w.Body.String(), `edugrade_goroutine_panics_total{worker="paper_parse"} 1`) {
		t.Fatal("missing paper parse panic counter")
	}
}

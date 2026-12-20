package observability

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestWorkerQueueSnapshotReplacesGauges(t *testing.T) {
	registry := NewRegistry()
	scrape := func() string {
		t.Helper()
		response := httptest.NewRecorder()
		registry.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("scrape: %d %s", response.Code, response.Body.String())
		}
		return response.Body.String()
	}
	if strings.Contains(scrape(), "edugrade_worker_queue_snapshot_timestamp_seconds") {
		t.Fatal("no successful sample should differ from an empty queue")
	}
	snapshot := workerruntime.OperationalMetrics{
		CollectedAt: time.Unix(200, 0),
		Queues: []workerruntime.OperationalQueueMetrics{
			{Queue: "ocr", Queued: 2, Leased: 3, Running: 1, DeadLetter: 4, OldestReadyAge: 25.5},
		},
		Heartbeats: []workerruntime.OperationalHeartbeatMetrics{{Service: "ocr-worker", Stale: 1}},
	}
	registry.SetWorkerQueueSnapshot(snapshot)
	body := scrape()
	for _, line := range []string{
		`edugrade_worker_queue_depth{queue="ocr",status="queued"} 2`,
		`edugrade_worker_queue_depth{queue="ocr",status="leased"} 3`,
		`edugrade_worker_queue_depth{queue="ocr",status="running"} 1`,
		`edugrade_worker_queue_depth{queue="ocr",status="dead_letter"} 4`,
		`edugrade_worker_oldest_queued_seconds{queue="ocr"} 25.5`,
		`edugrade_worker_stale_heartbeats{service="ocr-worker"} 1`,
		`edugrade_worker_queue_snapshot_timestamp_seconds 200`,
	} {
		if !strings.Contains(body, line+"\n") {
			t.Errorf("missing %s", line)
		}
	}
	registry.SetWorkerQueueSnapshot(workerruntime.OperationalMetrics{
		CollectedAt: time.Unix(230, 0),
		Queues:      []workerruntime.OperationalQueueMetrics{{Queue: "ocr"}},
	})
	body = scrape()
	if !strings.Contains(body, `edugrade_worker_queue_depth{queue="ocr",status="queued"} 0`+"\n") ||
		strings.Contains(body, `edugrade_worker_stale_heartbeats{service="ocr-worker"}`) {
		t.Fatal("new scrape must replace, rather than accumulate, the previous values")
	}
}

package capture

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

const capturePagesPath = "/api/v1/capture-batches/batch/pages"

type capturePagesResponse struct {
	Pages      []Page `json:"pages"`
	NextCursor string `json:"next_cursor"`
	HasMore    bool   `json:"has_more"`
}

func capturePagesRequest(t *testing.T, mux *http.ServeMux, query string) capturePagesResponse {
	t.Helper()
	return captureWorkflowJSON[capturePagesResponse](t, captureWorkflowRequest(t, mux, http.MethodGet, capturePagesPath+query, "", nil, nil), http.StatusOK)
}

func TestCapturePagesCursorSurvivesManualReorderAndRetiredAnchor(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, 11, 26, 8, 0, 0, 0, time.UTC)
	const (
		first  = "40000000-0000-4000-8000-000000000001"
		second = "40000000-0000-4000-8000-000000000002"
		third  = "40000000-0000-4000-8000-000000000003"
	)
	store.batches["batch"] = Batch{ID: "batch", TenantID: "tenant", Status: "draft"}
	for _, page := range []Page{
		{ID: first, TenantID: "tenant", CaptureBatchID: "batch", SequenceNo: 3, CreatedAt: now},
		{ID: second, TenantID: "tenant", CaptureBatchID: "batch", SequenceNo: 2, CreatedAt: now, Status: "deleted", Revision: 1},
		{ID: third, TenantID: "tenant", CaptureBatchID: "batch", SequenceNo: 4, CreatedAt: now.Add(time.Second)},
		{ID: "other-tenant", TenantID: "other", CaptureBatchID: "batch", SequenceNo: 1, CreatedAt: now.Add(-time.Second)},
		{ID: "other-batch", TenantID: "tenant", CaptureBatchID: "other", SequenceNo: 1, CreatedAt: now.Add(-time.Second)},
	} {
		store.pages[page.ID] = page
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/capture-batches/{id}/pages", NewHandler(store, nil, nil, nil, nil).ListPages)

	start := capturePagesRequest(t, mux, "?limit=1")
	if len(start.Pages) != 1 || start.Pages[0].ID != first || !start.HasMore || start.NextCursor == "" {
		t.Fatalf("unexpected first page: %+v", start)
	}

	// 翻页时原锚点可能已退出列表，剩余页面也可能调整顺序。
	delete(store.pages, first)
	sequence := 1
	if _, err := store.UpdatePage(t.Context(), "tenant", second, "operator", UpdatePageInput{Revision: 1, SequenceNo: &sequence}); err != nil {
		t.Fatal(err)
	}
	next := capturePagesRequest(t, mux, "?limit=2&cursor="+url.QueryEscape(start.NextCursor))
	if len(next.Pages) != 2 || next.Pages[0].ID != second || next.Pages[0].SequenceNo != 1 ||
		next.Pages[0].Status != "deleted" || next.Pages[1].ID != third || next.HasMore || next.NextCursor != "" {
		t.Fatalf("cursor omitted, reordered, or repeated pages: %+v", next)
	}

	empty := capturePagesRequest(t, mux, "?cursor="+url.QueryEscape(pagination.Encode(now.Add(time.Second), third)))
	if empty.Pages == nil || len(empty.Pages) != 0 || empty.HasMore || empty.NextCursor != "" {
		t.Fatalf("unexpected empty page: %+v", empty)
	}
}

func TestCapturePagesLimitsAndCursorValidation(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, 11, 26, 8, 0, 0, 0, time.UTC)
	for i := 1; i <= 501; i++ {
		id := fmt.Sprintf("40000000-0000-4000-8000-%012x", i)
		store.pages[id] = Page{ID: id, TenantID: "tenant", CaptureBatchID: "batch", SequenceNo: i, CreatedAt: now}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/capture-batches/{id}/pages", NewHandler(store, nil, nil, nil, nil).ListPages)

	for _, test := range []struct {
		query string
		want  int
	}{{"", 100}, {"?limit=500", 500}} {
		page := capturePagesRequest(t, mux, test.query)
		if len(page.Pages) != test.want || !page.HasMore || page.NextCursor == "" {
			t.Fatalf("query %q returned %d rows, has_more=%t, cursor=%q", test.query, len(page.Pages), page.HasMore, page.NextCursor)
		}
	}
	for _, query := range []string{
		"?limit=0", "?limit=501", "?cursor=bad-token",
		"?cursor=" + url.QueryEscape(pagination.Encode(now, "invalid-page-id")),
	} {
		requireCaptureWorkflowError(t, captureWorkflowRequest(t, mux, http.MethodGet, capturePagesPath+query, "", nil, nil), http.StatusBadRequest, "invalid_pagination")
	}
}

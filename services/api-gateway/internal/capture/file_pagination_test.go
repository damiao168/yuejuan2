package capture

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

func TestFailedFilesCursorKeepsBatchAndTenantBoundariesAfterRetry(t *testing.T) {
	const path = "/api/v1/capture-batches/batch/files"
	const first = "50000000-0000-4000-8000-000000000001"
	const middle = "50000000-0000-4000-8000-000000000002"
	const last = "50000000-0000-4000-8000-000000000003"
	at := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	for _, file := range []File{
		{ID: last, TenantID: "tenant", CaptureBatchID: "batch", Status: "failed", CreatedAt: at},
		{ID: middle, TenantID: "tenant", CaptureBatchID: "batch", Status: "completed", CreatedAt: at},
		{ID: first, TenantID: "tenant", CaptureBatchID: "batch", Status: "failed", CreatedAt: at},
		{ID: "foreign", TenantID: "other", CaptureBatchID: "batch", Status: "failed", CreatedAt: at.Add(-time.Second)},
		{ID: "elsewhere", TenantID: "tenant", CaptureBatchID: "other", Status: "failed", CreatedAt: at.Add(-time.Second)},
		{ID: "excluded", TenantID: "tenant", CaptureBatchID: "batch", Status: memoryExcludedFile, CreatedAt: at.Add(-time.Second)},
	} {
		store.files[file.ID] = file
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/capture-batches/{id}/files", NewHandler(store, nil, nil, nil, nil).ListFiles)
	type result struct {
		Files []File `json:"files"`
		Next  string `json:"next_cursor"`
		More  bool   `json:"has_more"`
	}
	list := func(query string) result {
		t.Helper()
		return captureWorkflowJSON[result](t, captureWorkflowRequest(t, mux, http.MethodGet, path+query, "", nil, nil), http.StatusOK)
	}
	start := list("?scope=failed&limit=1")
	if len(start.Files) != 1 || start.Files[0].ID != first || !start.More || start.Next != pagination.Encode(at, first) {
		t.Fatalf("unexpected first failure or cursor: %+v", start)
	}
	// 翻页前首个失败文件已重试成功，仍要找到同一时间上传的另一份失败文件。
	retried := store.files[first]
	retried.Status = "completed"
	store.files[first] = retried
	next := list("?scope=failed&limit=1&cursor=" + url.QueryEscape(start.Next))
	if len(next.Files) != 1 || next.Files[0].ID != last || next.More || next.Next != "" {
		t.Fatalf("failed files changed across the retry boundary: %+v", next)
	}
	all := list("?scope=all")
	if len(all.Files) != 3 || all.Files[0].ID != first || all.Files[0].Status != "completed" ||
		all.Files[1].ID != middle || all.Files[2].ID != last || all.More || all.Next != "" {
		t.Fatalf("wrong batch contents after retry: %+v", all)
	}
	for _, query := range []string{"?scope=unknown", "?scope=failed&cursor=broken"} {
		requireCaptureWorkflowError(t, captureWorkflowRequest(t, mux, http.MethodGet, path+query, "", nil, nil), http.StatusBadRequest, "invalid_pagination")
	}
}

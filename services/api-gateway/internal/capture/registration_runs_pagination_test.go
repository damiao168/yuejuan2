package capture

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestCaptureRegistrationRunListKeepsNewestTiedRunsWithinPageAndTenant(t *testing.T) {
	store := NewMemoryStore()
	store.pages["this-source"] = Page{TenantID: "tenant", SubmissionPageID: "submission-page"}
	store.pages["other-source"] = Page{TenantID: "tenant", SubmissionPageID: "other-page"}
	store.pages["other-tenant-source"] = Page{TenantID: "other-tenant", SubmissionPageID: "submission-page"}
	now := time.Date(2026, 11, 26, 8, 0, 0, 0, time.UTC)
	const (
		first  = "40000000-0000-4000-8000-000000000002"
		second = "40000000-0000-4000-8000-000000000001"
	)
	for _, run := range []RegistrationRun{
		{ID: first, CapturePageID: "this-source", SubmissionPageID: "submission-page", CreatedAt: now},
		{ID: second, CapturePageID: "this-source", SubmissionPageID: "submission-page", CreatedAt: now, ProcessingStatus: "invalidated"},
		{ID: "outside-page", CapturePageID: "other-source", SubmissionPageID: "other-page", CreatedAt: now.Add(time.Second)},
		{ID: "outside-tenant", CapturePageID: "other-tenant-source", SubmissionPageID: "submission-page", CreatedAt: now.Add(time.Second)},
	} {
		store.registrations[run.ID] = run
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/submission-pages/{id}/registration-runs", NewHandler(store, nil, nil, nil, nil).ListRegistrationRuns)
	const path = "/api/v1/submission-pages/submission-page/registration-runs"
	type pageResponse struct {
		Runs       []RegistrationRun `json:"runs"`
		NextCursor string            `json:"next_cursor"`
		HasMore    bool              `json:"has_more"`
	}
	load := func(query string) pageResponse {
		t.Helper()
		return captureWorkflowJSON[pageResponse](t, captureWorkflowRequest(t, mux, http.MethodGet, path+query, "", nil, nil), http.StatusOK)
	}
	start := load("?limit=1")
	if len(start.Runs) != 1 || start.Runs[0].ID != first || !start.HasMore || start.NextCursor == "" {
		t.Fatalf("unexpected first registration run: %+v", start)
	}
	next := load("?limit=1&cursor=" + url.QueryEscape(start.NextCursor))
	if len(next.Runs) != 1 || next.Runs[0].ID != second || next.Runs[0].ProcessingStatus != "invalidated" || next.HasMore || next.NextCursor != "" {
		t.Fatalf("unexpected last registration run: %+v", next)
	}
}

package capture

import (
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

type BatchPageFilter struct {
	After         pagination.Cursor
	AfterSequence int
	UseSequence   bool
	Scope         string
	Quality       string
	SubmissionID  string
	PageID        string
}

const captureQualityCategory = `(CASE
 WHEN page_identity->>'quality_status'='passed' THEN 'passed'
 WHEN page_identity->>'quality_status' IN ('review','failed') THEN 'attention'
 ELSE 'pending' END)`

func parseBatchPageFilter(w http.ResponseWriter, r *http.Request) (int, BatchPageFilter, bool) {
	query := r.URL.Query()
	order, scope, quality := query.Get("order"), query.Get("scope"), query.Get("quality")
	filter := BatchPageFilter{Scope: scope, Quality: quality, UseSequence: order == "sequence"}
	if order != "" && order != "created" && order != "sequence" {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "page order is invalid")
		return 0, filter, false
	}
	switch scope {
	case "", "all", "issues", "active", "quality":
	default:
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "page scope is invalid")
		return 0, filter, false
	}
	if quality != "" && (scope != "quality" || (quality != "all" && quality != "attention" && quality != "passed" && quality != "pending")) {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "page quality filter is invalid")
		return 0, filter, false
	}
	var err error
	if filter.SubmissionID, err = optionalCaptureUUID(query.Get("submission_id")); err == nil {
		filter.PageID, err = optionalCaptureUUID(query.Get("page_id"))
	}
	cursor := query.Get("cursor")
	if err != nil || filter.PageID != "" && cursor != "" {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "page and submission selectors must be UUIDs; page_id cannot be combined with cursor")
		return 0, filter, false
	}
	if !filter.UseSequence {
		var limit int
		var ok bool
		limit, filter.After, ok = capturePagination(w, r)
		return limit, filter, ok
	}
	limit, ok := capturePageLimit(w, r)
	if !ok {
		return 0, filter, false
	}
	if cursor == "" {
		return limit, filter, true
	}
	parts, err := pagination.DecodeParts(cursor, 2)
	if err == nil {
		filter.AfterSequence, err = strconv.Atoi(parts[0])
	}
	if err == nil {
		filter.After.ID, err = optionalCaptureUUID(parts[1])
	}
	if err != nil || filter.AfterSequence < 1 || filter.After.ID == "" {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "sequence cursor is invalid")
		return 0, filter, false
	}
	return limit, filter, true
}

func optionalCaptureUUID(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

func pageQualityCategory(page Page) string {
	switch page.PageIdentity["quality_status"] {
	case "passed":
		return "passed"
	case "review", "failed":
		return "attention"
	default:
		return "pending"
	}
}

func (filter BatchPageFilter) includes(page Page) bool {
	if filter.PageID != "" && filter.PageID != page.ID || filter.SubmissionID != "" && filter.SubmissionID != page.SubmissionID {
		return false
	}
	switch filter.Scope {
	case "issues":
		return page.Status == "needs_review" || page.Status == "quality_rejected" || page.Status == "failed"
	case "active":
		return page.Status != "deleted"
	case "quality":
		return page.Status != "deleted" && page.SubmissionPageID != "" &&
			(filter.Quality == "" || filter.Quality == "all" || filter.Quality == pageQualityCategory(page))
	}
	return true
}

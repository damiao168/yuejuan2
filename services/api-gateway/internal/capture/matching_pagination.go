package capture

import (
	"net/http"
	"net/url"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

type MatchingSubmissionSummary struct {
	ID               string `json:"id"`
	StudentID        string `json:"student_id,omitempty"`
	StudentName      string `json:"student_name,omitempty"`
	StudentNo        string `json:"student_no,omitempty"`
	StudentClassName string `json:"student_class_name,omitempty"`
	CandidateNo      string `json:"candidate_no,omitempty"`
	IdentityStatus   string `json:"identity_status"`
	IdentityRevision int    `json:"identity_revision"`
	PageCount        int    `json:"page_count"`
}

type MatchingSubmissionFilter struct {
	Limit        int
	AfterID      string
	SubmissionID string
}

type MatchingCandidateFilter struct {
	Limit        int
	AfterID      string
	SubmissionID string
	Search       string
}

type MatchingSubmissionPage struct {
	View        string                      `json:"view"`
	BatchID     string                      `json:"batch_id"`
	ExamID      string                      `json:"exam_id"`
	Submissions []MatchingSubmissionSummary `json:"submissions"`
	HasMore     bool                        `json:"has_more"`
	NextCursor  string                      `json:"next_cursor"`
}

type MatchingCandidatePage struct {
	View       string             `json:"view"`
	BatchID    string             `json:"batch_id"`
	ExamID     string             `json:"exam_id"`
	Candidates []StudentCandidate `json:"candidates"`
	HasMore    bool               `json:"has_more"`
	NextCursor string             `json:"next_cursor"`
}

func (h *Handler) listMatchingSubmissions(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit, after, selected, err := matchingPagination(query)
	if err != nil || after != "" && selected != "" {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "invalid matching submission limit, cursor or submission_id")
		return
	}
	page, err := h.store.ListMatchingSubmissions(r.Context(), mustUser(r).TenantID, r.PathValue("id"), MatchingSubmissionFilter{
		Limit: limit, AfterID: after, SubmissionID: selected,
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, page)
}

func (h *Handler) listMatchingCandidates(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit, after, selected, err := matchingPagination(query)
	search := strings.TrimSpace(query.Get("search"))
	if err != nil || selected == "" || len(search) > 240 {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "matching candidates require submission_id and a valid limit, cursor and search")
		return
	}
	page, err := h.store.ListMatchingCandidates(r.Context(), mustUser(r).TenantID, r.PathValue("id"), MatchingCandidateFilter{
		Limit: limit, AfterID: after, SubmissionID: selected, Search: search,
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, page)
}

func matchingPagination(query url.Values) (limit int, after string, selected string, err error) {
	limit, err = pagination.Limit(query.Get("limit"), capturePageDefaultLimit, capturePageMaxLimit)
	if err != nil {
		return
	}
	parts, err := pagination.DecodeParts(query.Get("cursor"), 1)
	if err != nil {
		return
	}
	if len(parts) > 0 {
		after, err = optionalCaptureUUID(parts[0])
		if err != nil {
			return
		}
	}
	selected, err = optionalCaptureUUID(query.Get("submission_id"))
	return
}

func finishMatchingPage[T any](items []T, limit int, id func(T) string) ([]T, bool, string) {
	if len(items) <= limit {
		return items, false, ""
	}
	return items[:limit], true, pagination.EncodeParts(id(items[limit-1]))
}

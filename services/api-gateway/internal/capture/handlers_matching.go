package capture

import (
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

const (
	capturePageDefaultLimit = 100
	capturePageMaxLimit     = 500
)

func (h *Handler) GetMatchingQueue(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Query().Get("view") {
	case "submissions":
		h.listMatchingSubmissions(w, r)
		return
	case "candidates":
		h.listMatchingCandidates(w, r)
		return
	}
	user := mustUser(r)
	// 缺少或未识别的 view 沿用旧版完整响应。移除前按运行手册核对使用量。
	queue, err := h.store.GetMatchingQueue(r.Context(), user.TenantID, r.PathValue("id"))
	h.observeLegacyMatching("queue", err)
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, queue)
}

func (h *Handler) ConfirmStudentMatch(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input ConfirmStudentMatchInput
	if !decodeStrict(w, r, &input) {
		return
	}
	out, err := h.store.ConfirmStudentMatch(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "capture.student_match_confirmed", "submission", out.ID, input.Reason)
	httpx.JSON(w, http.StatusOK, map[string]any{"submission": out})
}

func (h *Handler) MarkStudentUnknown(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input MarkStudentUnknownInput
	if !decodeStrict(w, r, &input) {
		return
	}
	out, err := h.store.MarkStudentUnknown(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "capture.student_marked_unknown", "submission", out.ID, input.Reason)
	httpx.JSON(w, http.StatusOK, map[string]any{"submission": out})
}

func (h *Handler) ConfirmPageMatch(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input ConfirmPageMatchInput
	if !decodeStrict(w, r, &input) {
		return
	}
	out, err := h.store.ConfirmPageMatch(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "capture.page_match_confirmed", "capture_page", out.ID, input.Reason)
	httpx.JSON(w, http.StatusOK, map[string]any{"page": out})
}

func (h *Handler) DeletePage(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input PageLifecycleInput
	if !decodeStrict(w, r, &input) {
		return
	}
	out, err := h.store.DeletePage(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "capture.page_deleted", "capture_page", out.ID, input.Reason)
	httpx.JSON(w, http.StatusOK, map[string]any{"page": out})
}

func (h *Handler) RestorePage(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input PageLifecycleInput
	if !decodeStrict(w, r, &input) {
		return
	}
	out, err := h.store.RestorePage(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "capture.page_restored", "capture_page", out.ID, input.Reason)
	httpx.JSON(w, http.StatusOK, map[string]any{"page": out})
}

func (h *Handler) SplitSubmission(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input SplitSubmissionInput
	if !decodeStrict(w, r, &input) {
		return
	}
	input.changesOnly = r.URL.Query().Get("view") == matchingOrganizationChangesView
	out, err := h.store.SplitSubmission(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if !input.changesOnly {
		h.observeLegacyMatching("split", err)
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "capture.submission_split", "capture_batch", out.BatchID, input.Reason)
	httpx.JSON(w, http.StatusOK, out)
}

func (h *Handler) MergeSubmissions(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input MergeSubmissionsInput
	if !decodeStrict(w, r, &input) {
		return
	}
	input.changesOnly = r.URL.Query().Get("view") == matchingOrganizationChangesView
	out, err := h.store.MergeSubmissions(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if !input.changesOnly {
		h.observeLegacyMatching("merge", err)
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "capture.submissions_merged", "capture_batch", out.BatchID, input.Reason)
	httpx.JSON(w, http.StatusOK, out)
}

func (h *Handler) observeLegacyMatching(operation string, err error) {
	if h.legacyMatchingObserver != nil {
		h.legacyMatchingObserver(operation, err == nil)
	}
}

func (h *Handler) ListPages(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	limit, filter, ok := parseBatchPageFilter(w, r)
	if !ok {
		return
	}
	out, err := h.store.ListPagesAfter(r.Context(), user.TenantID, r.PathValue("id"), filter, limit+1)
	if err != nil {
		writeError(w, r, err)
		return
	}
	hasMore := len(out) > limit
	nextCursor := ""
	if hasMore {
		out = out[:limit]
		last := out[limit-1]
		nextCursor = pagination.Encode(last.CreatedAt, last.ID)
		if filter.UseSequence {
			nextCursor = pagination.EncodeParts(strconv.Itoa(last.SequenceNo), last.ID)
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"pages": out, "next_cursor": nextCursor, "has_more": hasMore})
}

func capturePagination(w http.ResponseWriter, r *http.Request) (int, pagination.Cursor, bool) {
	limit, ok := capturePageLimit(w, r)
	if !ok {
		return 0, pagination.Cursor{}, false
	}
	after, err := pagination.Decode(r.URL.Query().Get("cursor"))
	if err == nil && after.ID != "" {
		var id uuid.UUID
		id, err = uuid.Parse(after.ID)
		if err == nil {
			after.ID = id.String()
		}
	}
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "cursor is invalid")
		return 0, pagination.Cursor{}, false
	}
	return limit, after, true
}

func capturePageLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	limit, err := pagination.Limit(r.URL.Query().Get("limit"), capturePageDefaultLimit, capturePageMaxLimit)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "limit must be between 1 and 500")
	}
	return limit, err == nil
}

func (h *Handler) UpdatePage(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input UpdatePageInput
	if !decodeStrict(w, r, &input) {
		return
	}
	out, err := h.store.UpdatePage(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "capture_page.updated", "capture_page", out.ID, "update capture page order or rotation")
	httpx.JSON(w, http.StatusOK, map[string]any{"page": out})
}

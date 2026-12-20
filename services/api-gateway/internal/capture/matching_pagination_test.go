package capture

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

func matchingPageRequest(h *Handler, tenantID, batchID string, query url.Values) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, "/matching-queue?"+query.Encode(), nil)
	request = request.WithContext(auth.WithUser(request.Context(), auth.User{TenantID: tenantID}))
	request.SetPathValue("id", batchID)
	out := httptest.NewRecorder()
	h.GetMatchingQueue(out, request)
	return out
}

func decodeMatchingPage[T any](t *testing.T, recorder *httptest.ResponseRecorder) T {
	t.Helper()
	var page T
	if recorder.Code != http.StatusOK {
		t.Fatalf("matching page returned %d: %s", recorder.Code, recorder.Body)
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func TestMatchingPageRejectsInvalidFilters(t *testing.T) {
	h := NewHandler(NewMemoryStore(), nil, nil, nil, nil)
	id := uuid.NewString()
	for _, query := range []url.Values{
		{"view": {"submissions"}, "limit": {"501"}},
		{"view": {"submissions"}, "cursor": {"???"}},
		{"view": {"submissions"}, "cursor": {pagination.EncodeParts("not a UUID")}},
		{"view": {"submissions"}, "submission_id": {"invalid"}},
		{"view": {"submissions"}, "submission_id": {id}, "cursor": {pagination.EncodeParts(id)}},
		{"view": {"candidates"}},
		{"view": {"candidates"}, "submission_id": {id}, "search": {strings.Repeat("测", 81)}},
	} {
		response := matchingPageRequest(h, "tenant", "batch", query)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s returned %d, want 400", query.Encode(), response.Code)
		}
	}
}

func TestMatchingPagesKeepTenantAndBatchBoundary(t *testing.T) {
	const tenant, batch, otherBatch = "tenant", "batch", "other-batch"
	store := NewMemoryStore()
	store.batches[batch] = Batch{ID: batch, TenantID: tenant, ExamID: "exam"}
	store.batches[otherBatch] = Batch{ID: otherBatch, TenantID: tenant, ExamID: "exam"}
	first := "00000000-0000-0000-0000-000000000001"
	second := "00000000-0000-0000-0000-000000000002"
	other := "00000000-0000-0000-0000-000000000003"
	for _, sub := range []string{first, second, other} {
		store.identities[sub] = MatchingSubmission{ID: sub, CandidateNo: sub, IdentityStatus: "matched", IdentityRevision: 4}
	}
	store.pages["one"] = Page{TenantID: tenant, CaptureBatchID: batch, SubmissionID: first}
	store.pages["two"] = Page{TenantID: tenant, CaptureBatchID: batch, SubmissionID: second, Status: "deleted"}
	store.pages["three"] = Page{TenantID: tenant, CaptureBatchID: otherBatch, SubmissionID: other}
	store.pages["four"] = Page{TenantID: tenant, CaptureBatchID: otherBatch, SubmissionID: first}
	h := NewHandler(store, nil, nil, nil, nil)
	query := url.Values{"view": {"submissions"}, "limit": {"1"}}
	page := decodeMatchingPage[MatchingSubmissionPage](t, matchingPageRequest(h, tenant, batch, query))
	if page.View != "submissions" || page.BatchID != batch || page.ExamID != "exam" || !page.HasMore || page.NextCursor == "" ||
		len(page.Submissions) != 1 || page.Submissions[0].ID != first || page.Submissions[0].PageCount != 1 ||
		page.Submissions[0].IdentityStatus != "matched" || page.Submissions[0].IdentityRevision != 4 {
		t.Fatalf("invalid first page: %+v", page)
	}
	query.Set("cursor", page.NextCursor)
	page = decodeMatchingPage[MatchingSubmissionPage](t, matchingPageRequest(h, tenant, batch, query))
	if page.HasMore || page.NextCursor != "" || len(page.Submissions) != 1 || page.Submissions[0].ID != second || page.Submissions[0].PageCount != 1 {
		t.Fatalf("invalid last page: %+v", page)
	}
	if result := matchingPageRequest(h, "foreign-tenant", batch, query); result.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant page returned %d", result.Code)
	}
	query = url.Values{"view": {"candidates"}, "submission_id": {other}}
	if result := matchingPageRequest(h, tenant, batch, query); result.Code != http.StatusNotFound {
		t.Fatalf("cross-batch candidate page returned %d", result.Code)
	}
	query.Set("submission_id", first)
	candidates := decodeMatchingPage[MatchingCandidatePage](t, matchingPageRequest(h, tenant, batch, query))
	if candidates.View != "candidates" || candidates.BatchID != batch || candidates.Candidates == nil || len(candidates.Candidates) != 0 {
		t.Fatalf("memory matching has no frozen roster: %+v", candidates)
	}
}

func TestMatchingSubmissionProjectionRejectsPartialRead(t *testing.T) {
	interrupted := errors.New("synthetic submission stream interrupted")
	for _, streamError := range []error{nil, interrupted} {
		store := printLedgerStore(t, []printLedgerQuery{
			{fragments: []string{"FROM capture_batch", "tenant_id=$1"}, args: []driver.Value{"tenant", "batch"}, columns: 1, values: [][]driver.Value{{"exam"}}},
			{
				fragments: []string{"s.id>$5::uuid", "ORDER BY s.id LIMIT $4", "p.capture_batch_id=$2::uuid", "c.tenant_id=s.tenant_id"},
				args:      []driver.Value{"tenant", "batch", "exam", int64(2), "after"}, columns: 9,
				values:  [][]driver.Value{{"next", "student", "Student Name", "001", "Class", "ocr-001", "matched", int64(7), int64(2)}},
				readErr: streamError,
			},
		})
		page, err := store.ListMatchingSubmissions(t.Context(), "tenant", "batch", MatchingSubmissionFilter{Limit: 1, AfterID: "after"})
		if !errors.Is(err, streamError) {
			t.Fatalf("matching projection error: %v, want %v", err, streamError)
		}
		if streamError != nil {
			if len(page.Submissions) != 0 {
				t.Fatalf("failed matching projection returned a partial page: %+v", page)
			}
			continue
		}
		if len(page.Submissions) != 1 || page.Submissions[0].PageCount != 2 || page.Submissions[0].StudentNo != "001" ||
			page.Submissions[0].CandidateNo != "ocr-001" || page.Submissions[0].IdentityRevision != 7 || page.HasMore {
			t.Fatalf("matching projection lost the final row: %+v", page)
		}
	}
}

func TestMatchingCandidateProjectionReturnsNoRowsWhenBatchOrSelectionCannotBeVerified(t *testing.T) {
	batch := printLedgerQuery{
		fragments: []string{"FROM capture_batch", "tenant_id=$1"}, args: []driver.Value{"tenant", "batch"}, columns: 1, values: [][]driver.Value{{"exam"}},
	}
	selected := printLedgerQuery{
		fragments: []string{"s.exam_id=$3::uuid", "p.capture_batch_id=$2::uuid"},
		args:      []driver.Value{"tenant", "batch", "exam", "selected"}, columns: 1, values: [][]driver.Value{{"selected"}},
	}
	roster := printLedgerQuery{
		fragments: []string{"c.tenant_id=$1 AND c.exam_id=$3::uuid", "s.id<>$4::uuid", "a.tenant_id=$1 AND a.exam_id=$3::uuid", "LIMIT $5"},
		args:      []driver.Value{"tenant", "batch", "exam", "selected", int64(2), "literal", "after"}, columns: 5,
		values: [][]driver.Value{{"next", "002", "Frozen", "class", "Frozen Class"}, {"tail", "003", "Later", "class", "Frozen Class"}},
	}
	filter := MatchingCandidateFilter{Limit: 1, SubmissionID: "selected", AfterID: "after", Search: "literal"}
	for _, checksBeforeRoster := range []int{0, 1} {
		// 批次或答卷消失时停止，不发出冻结名册查询。
		queries := []printLedgerQuery{batch, selected}
		queries[checksBeforeRoster].values = nil
		store := printLedgerStore(t, queries[:checksBeforeRoster+1])
		page, err := store.ListMatchingCandidates(t.Context(), "tenant", "batch", filter)
		if !errors.Is(err, ErrNotFound) || len(page.Candidates) != 0 {
			t.Fatalf("missing matching scope returned %+v and %v", page, err)
		}
	}
	store := printLedgerStore(t, []printLedgerQuery{batch, selected, roster})
	page, err := store.ListMatchingCandidates(t.Context(), "tenant", "batch", filter)
	if err != nil || len(page.Candidates) != 1 || page.Candidates[0].Name != "Frozen" || !page.HasMore ||
		page.NextCursor != pagination.EncodeParts("next") {
		t.Fatalf("matching roster did not emit the selected page and its cursor: %+v err=%v", page, err)
	}
}

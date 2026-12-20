package capture

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

type legacyMatchingObservation struct {
	operation string
	success   bool
}

func TestLegacyMatchingQueueObservesOnlyFullResponses(t *testing.T) {
	const tenant, batch = "tenant", "batch"
	const submissionID = "00000000-0000-0000-0000-000000000001"
	store := NewMemoryStore()
	store.batches[batch] = Batch{ID: batch, TenantID: tenant, ExamID: "exam"}
	store.identities[submissionID] = MatchingSubmission{ID: submissionID}
	store.pages["page"] = Page{ID: "page", TenantID: tenant, CaptureBatchID: batch, SubmissionID: submissionID}
	var observations []legacyMatchingObservation
	h := NewHandler(store, nil, nil, nil, nil).WithLegacyMatchingObserver(func(operation string, success bool) {
		observations = append(observations, legacyMatchingObservation{operation, success})
	})
	want, err := store.GetMatchingQueue(t.Context(), tenant, batch)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []url.Values{nil, {"view": {"old-client-view"}}} {
		got := decodeMatchingPage[MatchingQueue](t, matchingPageRequest(h, tenant, batch, query))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("legacy matching queue changed: got %+v, want %+v", got, want)
		}
	}
	if got := matchingPageRequest(h, "other-tenant", batch, nil); got.Code != http.StatusNotFound {
		t.Fatalf("read from another tenant returned %d, want 404", got.Code)
	}
	decodeMatchingPage[MatchingSubmissionPage](t, matchingPageRequest(h, tenant, batch, url.Values{"view": {"submissions"}}))
	decodeMatchingPage[MatchingCandidatePage](t, matchingPageRequest(h, tenant, batch, url.Values{"view": {"candidates"}, "submission_id": {submissionID}}))
	if want := []legacyMatchingObservation{{"queue", true}, {"queue", true}, {"queue", false}}; !slices.Equal(observations, want) {
		t.Fatalf("observed %+v, want %+v", observations, want)
	}
}

type organizationCompatibilityStore struct {
	Store
	response    MatchingQueue
	err         error
	changesOnly []bool
}

func (s *organizationCompatibilityStore) SplitSubmission(_ context.Context, _, _, _ string, input SplitSubmissionInput) (MatchingQueue, error) {
	s.changesOnly = append(s.changesOnly, input.changesOnly)
	return s.response, s.err
}

func (s *organizationCompatibilityStore) MergeSubmissions(_ context.Context, _, _, _ string, input MergeSubmissionsInput) (MatchingQueue, error) {
	s.changesOnly = append(s.changesOnly, input.changesOnly)
	return s.response, s.err
}

func TestLegacyMatchingOrganizationPreservesFullResponses(t *testing.T) {
	for _, operation := range []string{"split", "merge"} {
		t.Run(operation, func(t *testing.T) {
			store := &organizationCompatibilityStore{}
			var observations []legacyMatchingObservation
			h := NewHandler(store, nil, nil, nil, nil).WithLegacyMatchingObserver(func(operation string, success bool) {
				observations = append(observations, legacyMatchingObservation{operation, success})
			})
			handler := h.SplitSubmission
			if operation == "merge" {
				handler = h.MergeSubmissions
			}
			request := func(query, body string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(http.MethodPost, "/submissions/"+operation+query, strings.NewReader(body))
				r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "actor", TenantID: "tenant"}))
				r.SetPathValue("id", "batch")
				response := httptest.NewRecorder()
				handler(response, r)
				return response
			}
			store.response = MatchingQueue{
				BatchID: "batch", ExamID: "exam",
				Submissions: []MatchingSubmission{{ID: "submission", Pages: []Page{{ID: "page"}}}},
				Candidates:  []StudentCandidate{{ID: "candidate"}},
			}
			for _, query := range []string{"", "?view=old-client-view"} {
				got := decodeMatchingPage[MatchingQueue](t, request(query, "{}"))
				if !reflect.DeepEqual(got, store.response) {
					t.Fatalf("legacy organization response changed: got %+v, want %+v", got, store.response)
				}
			}
			store.response.View = matchingOrganizationChangesView
			store.response.Candidates = []StudentCandidate{}
			got := decodeMatchingPage[MatchingQueue](t, request("?view=changes", "{}"))
			if !reflect.DeepEqual(got, store.response) {
				t.Fatalf("changes response changed: got %+v, want %+v", got, store.response)
			}
			store.err = ErrConflict
			if got := request("", "{}"); got.Code != http.StatusConflict {
				t.Fatalf("legacy store error returned %d, want 409", got.Code)
			}
			if got := request("", "not JSON"); got.Code != http.StatusBadRequest {
				t.Fatalf("invalid body returned %d, want 400", got.Code)
			}
			if want := []bool{false, false, true, false}; !slices.Equal(store.changesOnly, want) {
				t.Fatalf("changes flags are %v, want %v", store.changesOnly, want)
			}
			if want := []legacyMatchingObservation{{operation, true}, {operation, true}, {operation, false}}; !slices.Equal(observations, want) {
				t.Fatalf("observed %+v, want %+v", observations, want)
			}
		})
	}
}

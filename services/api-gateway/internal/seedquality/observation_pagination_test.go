package seedquality

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

const observationListURL = "/api/v1/seed-observations"

type observationListResponse struct {
	Observations []Observation `json:"observations"`
	HasMore      bool          `json:"has_more"`
	NextCursor   string        `json:"next_cursor"`
}

func TestListObservationsPagesThroughTiesWithinManagedSchool(t *testing.T) {
	store, identities := NewMemoryStore(), auth.NewMemoryStore()
	user := auth.User{ID: "manager", TenantID: "tenant-a", Roles: []string{"school_admin"},
		DataScope: map[string]any{"scope": "school", "school_id": "school-a"}}
	for _, boundary := range []auth.ResourceBoundary{
		{TenantID: "tenant-a", SchoolID: "school-a", ExamID: "exam-a"},
		{TenantID: "tenant-a", SchoolID: "school-b", ExamID: "exam-b"},
	} {
		identities.AddResourceBoundary("exam", boundary.ExamID, boundary)
	}
	scope, err := identities.ResolveAccessScope(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	ctx := auth.WithAccessScope(auth.WithUser(t.Context(), user), scope)
	handler := NewHandler(NewService(store, nil, nil), identities)
	observedAt := time.Date(2026, 11, 20, 10, 30, 0, 123000, time.UTC)
	put := func(number int, tenantID, examID, questionID, graderID string, at time.Time) {
		id := observationFixtureID(number)
		store.observations[taskKey(tenantID, id)] = memoryObservation{tenantID: tenantID, value: Observation{
			ID: id, ExamID: examID, QuestionID: questionID, GraderID: graderID, ObservedAt: at,
		}}
	}
	// 同一时刻的校外记录夹在分页边界中。它不能占用本校的名额或令本校记录错过下一页。
	put(8, "tenant-b", "exam-a", "question-a", "grader-a", observedAt)
	put(7, "tenant-a", "exam-a", "question-a", "grader-a", observedAt)
	put(6, "tenant-a", "exam-b", "question-a", "grader-a", observedAt)
	put(5, "tenant-a", "exam-a", "question-a", "grader-a", observedAt)
	put(4, "tenant-a", "exam-a", "question-a", "grader-b", observedAt)
	put(3, "tenant-a", "exam-a", "question-a", "grader-a", observedAt)
	put(2, "tenant-a", "exam-a", "question-b", "grader-a", observedAt)
	put(1, "tenant-a", "exam-a", "question-a", "grader-a", observedAt.Add(-time.Second))

	const filters = "?limit=2&question_id=question-a&grader_id=grader-a"
	first := readObservationPage(t, handler, ctx, filters)
	wantCursor := pagination.Encode(observedAt, observationFixtureID(5))
	if got := observationIDs(first.Observations); !slices.Equal(got, []string{observationFixtureID(7), observationFixtureID(5)}) ||
		!first.HasMore || first.NextCursor != wantCursor {
		t.Fatalf("first page = %+v", first)
	}
	put(9, "tenant-a", "exam-a", "question-a", "grader-a", observedAt.Add(time.Second))
	nextPage := filters + "&cursor=" + url.QueryEscape(first.NextCursor)
	second := readObservationPage(t, handler, ctx, nextPage)
	if got := observationIDs(second.Observations); !slices.Equal(got, []string{observationFixtureID(3), observationFixtureID(1)}) ||
		second.HasMore || second.NextCursor != "" {
		t.Fatalf("second page = %+v", second)
	}
	foreign := readObservationPage(t, handler, ctx, nextPage+"&exam_id=exam-b")
	if foreign.Observations == nil || len(foreign.Observations) != 0 || foreign.HasMore || foreign.NextCursor != "" {
		t.Fatalf("foreign school page = %+v", foreign)
	}
}

func TestListObservationsPaginationDefaultsAndValidation(t *testing.T) {
	store := NewMemoryStore()
	user := auth.User{ID: "manager", TenantID: "tenant-a"}
	userCtx := auth.WithUser(t.Context(), user)
	ctx := auth.WithAccessScope(userCtx, auth.AccessScope{TenantID: user.TenantID, ActorID: user.ID, TenantWide: true})
	handler := NewHandler(NewService(store, nil, nil), nil)
	observedAt := time.Date(2026, 11, 20, 10, 30, 0, 0, time.UTC)
	for index := 1; index <= 101; index++ {
		id := observationFixtureID(index)
		store.observations[taskKey(user.TenantID, id)] = memoryObservation{tenantID: user.TenantID, value: Observation{ID: id, ObservedAt: observedAt}}
	}

	page := readObservationPage(t, handler, ctx, "")
	if len(page.Observations) != 100 || !page.HasMore || page.NextCursor != pagination.Encode(observedAt, observationFixtureID(2)) {
		t.Fatalf("default page count=%d hasMore=%t cursor=%q", len(page.Observations), page.HasMore, page.NextCursor)
	}
	for _, query := range []string{"?limit=0", "?limit=201", "?limit=x", "?cursor=%21", "?cursor=" + pagination.Encode(observedAt, "not-a-uuid")} {
		response := requestObservationPage(handler, ctx, query)
		if response.Code != http.StatusBadRequest || response.Header().Get(httpx.ErrorCodeHeader) != "invalid_pagination" {
			t.Errorf("%s: status=%d body=%s", query, response.Code, response.Body)
		}
	}
	if response := requestObservationPage(handler, userCtx, "?cursor=%21"); response.Code != http.StatusForbidden {
		t.Errorf("missing scope: status=%d body=%s", response.Code, response.Body)
	}
}

func observationFixtureID(number int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012x", number)
}

func observationIDs(observations []Observation) []string {
	ids := make([]string, 0, len(observations))
	for _, item := range observations {
		ids = append(ids, item.ID)
	}
	return ids
}

func readObservationPage(t *testing.T, handler *Handler, ctx context.Context, query string) observationListResponse {
	t.Helper()
	response := requestObservationPage(handler, ctx, query)
	var page observationListResponse
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || response.Code != http.StatusOK {
		t.Fatalf("%s: status=%d body=%s err=%v", query, response.Code, response.Body, err)
	}
	return page
}

func requestObservationPage(handler *Handler, ctx context.Context, query string) *httptest.ResponseRecorder {
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, observationListURL+query, nil)
	response := httptest.NewRecorder()
	handler.ListObservations(response, request)
	return response
}

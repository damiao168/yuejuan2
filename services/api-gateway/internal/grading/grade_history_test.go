package grading

import (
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
	"edugrade-enterprise/services/api-gateway/internal/paper"
)

type gradeHistoryReply struct {
	Grades           []Grade `json:"grades"`
	HasMore          bool    `json:"has_more"`
	NextCursor       string  `json:"next_cursor"`
	ScoringRunItemID string  `json:"scoring_run_item_id"`
}

func TestGradeHistoryOptInPreservesLegacyAccessToOlderVersion(t *testing.T) {
	const tenantID, segmentID = "tenant-a", "segment-a"
	store := NewMemoryStore()
	store.AddContext(tenantID, segmentID, paper.Question{})
	createdAt := time.Date(2026, 11, 26, 8, 30, 0, 123000, time.UTC)
	for index := 1; index <= 101; index++ {
		// 给所有记录相同时间，迫使下一页通过 ID 继续定位旧版本。
		grade := Grade{ID: fmt.Sprintf("ai-grade-%03d", index), CreatedAt: createdAt, AnswerVersion: fmt.Sprint(index)}
		store.grades[key(tenantID, segmentID)] = append(store.grades[key(tenantID, segmentID)], grade)
	}
	store.grades[key("tenant-b", segmentID)] = []Grade{{ID: "foreign", CreatedAt: createdAt.Add(time.Second)}}
	handler := NewHandler(store, NewEngine(), nil)

	legacy := readGradeHistory(t, handler, tenantID, segmentID, "")
	if len(legacy.Grades) != 101 || legacy.Grades[100].AnswerVersion != "1" || legacy.HasMore || legacy.NextCursor != "" {
		t.Fatalf("legacy history count=%d hasMore=%v cursor=%q", len(legacy.Grades), legacy.HasMore, legacy.NextCursor)
	}
	first := readGradeHistory(t, handler, tenantID, segmentID, "?cursor=")
	if len(first.Grades) != 100 || first.Grades[0].ID != "ai-grade-101" ||
		!first.HasMore || first.NextCursor != pagination.Encode(createdAt, "ai-grade-002") {
		t.Fatalf("first page count=%d hasMore=%v cursor=%q", len(first.Grades), first.HasMore, first.NextCursor)
	}
	store.grades[key(tenantID, segmentID)] = append(store.grades[key(tenantID, segmentID)], Grade{ID: "ai-grade-102", CreatedAt: createdAt.Add(time.Second)})
	second := readGradeHistory(t, handler, tenantID, segmentID, "?limit=1&cursor="+url.QueryEscape(first.NextCursor))
	if got := gradeHistoryIDs(second.Grades); !slices.Equal(got, []string{"ai-grade-001"}) || second.Grades[0].AnswerVersion != "1" ||
		second.HasMore || second.NextCursor != "" {
		t.Fatalf("second page = %+v", second)
	}
}

func TestGradeHistoryRejectsInvalidPagination(t *testing.T) {
	handler := NewHandler(NewMemoryStore(), NewEngine(), nil)
	for _, query := range []string{"?limit=0", "?limit=501", "?limit=x", "?cursor=%21"} {
		response := requestGradeHistory(t, handler, "tenant-a", "segment-a", query)
		if response.Code != http.StatusBadRequest || response.Header().Get(httpx.ErrorCodeHeader) != "invalid_pagination" {
			t.Errorf("%s status=%d body=%s", query, response.Code, response.Body)
		}
	}
}

func TestGradeHistoryRejectsMalformedRunItemSelection(t *testing.T) {
	store := NewMemoryStore()
	store.AddContext("tenant-a", "segment-a", paper.Question{})
	handler := NewHandler(store, NewEngine(), nil)
	const selector = "?scoring_run_item_id=00000000-0000-4000-8000-000000000001"
	for _, query := range []string{"?scoring_run_item_id=", "?scoring_run_item_id=invalid", selector + "&cursor=", selector + "&limit=1"} {
		response := requestGradeHistory(t, handler, "tenant-a", "segment-a", query)
		if response.Code != http.StatusBadRequest || response.Header().Get(httpx.ErrorCodeHeader) != "invalid_grade_history_selection" {
			t.Errorf("%s status=%d body=%s", query, response.Code, response.Body)
		}
	}
	page := readGradeHistory(t, handler, "tenant-a", "segment-a", selector)
	if page.Grades == nil || len(page.Grades) != 0 || page.HasMore || page.NextCursor != "" ||
		page.ScoringRunItemID != "00000000-0000-4000-8000-000000000001" {
		t.Fatalf("empty result = %+v", page)
	}
}

func requestGradeHistory(t *testing.T, handler *Handler, tenantID, segmentID, query string) *httptest.ResponseRecorder {
	t.Helper()
	ctx := auth.WithUser(t.Context(), auth.User{ID: "manager", TenantID: tenantID})
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/answer-segments/"+segmentID+"/ai-grades"+query, nil)
	request.SetPathValue("id", segmentID)
	response := httptest.NewRecorder()
	handler.ListGrades(response, request)
	return response
}

func readGradeHistory(t *testing.T, handler *Handler, tenantID, segmentID, query string) gradeHistoryReply {
	t.Helper()
	response := requestGradeHistory(t, handler, tenantID, segmentID, query)
	var result gradeHistoryReply
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != http.StatusOK {
		t.Fatalf("%s status=%d body=%s err=%v", query, response.Code, response.Body, err)
	}
	return result
}

func gradeHistoryIDs(grades []Grade) []string {
	ids := make([]string, 0, len(grades))
	for _, grade := range grades {
		ids = append(ids, grade.ID)
	}
	return ids
}

package platformschools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublicSchoolOnlyReturnsActiveKnownCodeAndDisplayName(t *testing.T) {
	store := NewMemoryStore()
	for _, item := range []PlatformSchoolSummary{{TenantID: "private-id", Code: "known", Name: "示例学校", Status: "active"}, {TenantID: "disabled", Code: "disabled", Name: "停用学校", Status: "suspended"}, {TenantID: "platform", Code: "platform", Name: "平台", Status: "active"}} {
		store.PutSchool(item)
	}
	handler := NewHandler(store)
	for _, code := range []string{"known", "disabled", "platform", "missing"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/public/schools/"+code, nil)
		req.SetPathValue("code", code)
		rec := httptest.NewRecorder()
		handler.PublicSchool(rec, req)
		if code != "known" {
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s status=%d", code, rec.Code)
			}
			continue
		}
		var body map[string]map[string]any
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil || len(body) != 1 || len(body["school"]) != 2 || body["school"]["name"] != "示例学校" || body["school"]["code"] != "known" {
			t.Fatalf("public body=%d %s", rec.Code, rec.Body)
		}
	}
}

func TestPublicSchoolLookupRateLimitIgnoresUntrustedForwardedHeader(t *testing.T) {
	handler := LimitPublicSchoolRead(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }, nil, false)
	for i := range 61 {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/public/schools/known", nil)
		req.RemoteAddr = "192.0.2.1:12345"
		req.Header.Set("X-Forwarded-For", string(rune(i+65)))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if i < 60 && rec.Code != http.StatusNoContent || i == 60 && (rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "60") {
			t.Fatalf("attempt=%d status=%d", i, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/public/schools/known", nil)
	req.RemoteAddr = "192.0.2.2:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("independent source=%d", rec.Code)
	}
}

type unavailablePublicSchoolLimiter struct{}

func (unavailablePublicSchoolLimiter) Allow(context.Context, string) (bool, error) {
	return false, errors.New("private Redis connection error")
}

func TestPublicSchoolLookupLimiterOutagePolicy(t *testing.T) {
	calls := 0
	lookup := func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusNoContent)
	}
	request := func(handler http.Handler) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/public/schools/known", nil))
		return rec
	}

	strict := request(LimitPublicSchoolRead(lookup, unavailablePublicSchoolLimiter{}, true))
	if calls != 0 || strict.Code != http.StatusServiceUnavailable ||
		strict.Header().Get("X-EduGrade-Error-Code") != "school_lookup_limiter_unavailable" ||
		strict.Header().Get("Retry-After") != "" || strings.Contains(strict.Body.String(), "private Redis") {
		t.Fatalf("strict outage reached lookup or exposed dependency details: calls=%d status=%d body=%s", calls, strict.Code, strict.Body)
	}

	// 允许降级的网关在整个故障期间沿用同一个内存桶，不能为每次失败重置额度。
	local := LimitPublicSchoolRead(lookup, unavailablePublicSchoolLimiter{}, false)
	for index := range publicSchoolReadQuota {
		if response := request(local); response.Code != http.StatusNoContent {
			t.Fatalf("local fallback request %d: %d %s", index, response.Code, response.Body)
		}
	}
	limited := request(local)
	if calls != 60 || limited.Code != http.StatusTooManyRequests ||
		limited.Header().Get("Retry-After") != "60" ||
		limited.Header().Get("X-EduGrade-Error-Code") != "school_lookup_rate_limited" {
		t.Fatalf("local fallback exceeded its quota or changed retry response: calls=%d status=%d body=%s", calls, limited.Code, limited.Body)
	}
}

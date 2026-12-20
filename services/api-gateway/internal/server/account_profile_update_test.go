package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/exam"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/middleware"
	"edugrade-enterprise/services/api-gateway/internal/org"
	"edugrade-enterprise/services/api-gateway/internal/paper"
)

// 未分配任务且没有管理权限的教师仍可编辑本人资料。用浏览器 Cookie 验证写入口和改号后的旧会话。
func TestAccountProfileUpdateBrowserRoute(t *testing.T) {
	store := testAuthStoreWithPermissions(t, nil)
	actor, err := store.FindUserByLogin(t.Context(), "demo", "teacher")
	if err != nil {
		t.Fatal(err)
	}
	actor.DataScope = nil
	store.AddUser(actor)
	cfg := testConfig()
	cfg.Service.Environment = "production"
	cfg.Auth.SessionCookieName = auth.DefaultSessionCookieName
	router := NewRouter(cfg, logger.New(io.Discard, "error"), nil, store, org.NewMemoryStore(), exam.NewMemoryStore(), paper.NewMemoryStore())
	session, _ := e2eBrowserLogin(t, router, "demo", "teacher", "secret123", nil)
	if session == nil {
		t.Fatal("missing session cookie")
	}
	const rename = `{"display_name":"Updated","employee_no":"","expected_display_name":"Teacher","expected_employee_no":"","expected_phone_masked":""}`
	const change = `{"display_name":"Updated","employee_no":"T-1","expected_display_name":"Updated","expected_employee_no":"","expected_phone_masked":""}`
	for _, tc := range []struct {
		body, csrf string
		cookie     *http.Cookie
		status     int
		contains   string
	}{
		{rename, "1", nil, 401, "unauthenticated"},
		{rename, "", session, 403, "csrf_validation_failed"},
		{rename, "1", session, 200, `"school_id":""`},
		{change, "1", session, 200, `"login_identity_changed":true`},
		{change, "1", session, 401, "unauthenticated"},
	} {
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/auth/profile", strings.NewReader(tc.body))
		if tc.cookie != nil {
			req.AddCookie(tc.cookie)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(middleware.CSRFHeaderName, tc.csrf)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.contains) {
			t.Fatalf("expected %d/%s, received %d %s", tc.status, tc.contains, rec.Code, rec.Body)
		}
	}
	if updated, err := store.FindUserByLogin(t.Context(), "demo", "T-1"); err != nil || updated.ID != actor.ID || updated.Username != actor.Username || updated.DisplayName != "Updated" {
		t.Fatalf("new employee number does not resolve to same user: %v", err)
	}
}

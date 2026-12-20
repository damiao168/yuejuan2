package server

import (
	"encoding/csv"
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

func TestBrowserAuditExportWithoutCommandKeyCanDownloadLargeCSV(t *testing.T) {
	const rowCount = 601
	store := testAuthStoreWithPermissions(t, []string{"audit:export"})
	actor, err := store.FindUserByLogin(t.Context(), "demo", "teacher")
	if err != nil {
		t.Fatal(err)
	}
	actor.Roles = []string{"tenant_admin"}
	actor.DataScope = map[string]any{"scope": "tenant"}
	store.AddUser(actor)
	snapshot := strings.Repeat("a", 2048)
	for range rowCount {
		if err := store.Audit(t.Context(), auth.AuditEvent{
			TenantID: actor.TenantID, ActorID: actor.ID, Action: "synthetic.export",
			BeforeValue: map[string]any{"snapshot": snapshot, "private_key": "synthetic-secret"},
			AfterValue:  map[string]any{"snapshot": snapshot}, Reason: "=1+1",
		}); err != nil {
			t.Fatal(err)
		}
	}
	cfg := testConfig()
	cfg.Service.Environment = "production"
	cfg.Auth.SessionCookieName = auth.DefaultSessionCookieName
	router := NewRouter(cfg, logger.New(io.Discard, "error"), nil, store, org.NewMemoryStore(), exam.NewMemoryStore(), paper.NewMemoryStore())
	session, _ := e2eBrowserLogin(t, router, "demo", "teacher", "secret123", nil)
	if session == nil {
		t.Fatal("missing browser session cookie")
	}
	export := func(csrf string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/audit-logs/export?action=synthetic.export", nil)
		req.AddCookie(session)
		req.Header.Set(middleware.CSRFHeaderName, csrf)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if rec := export(""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "csrf_validation_failed") {
		t.Fatalf("export without CSRF marker returned %d %s", rec.Code, rec.Body.String())
	}
	// 跨过三页及通用收据的 2 MiB 上限，同时验证浏览器请求仍经过 Cookie 和 CSRF 守卫。
	rec := export("1")
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") || rec.Code != http.StatusOK || rec.Body.Len() <= 2*1024*1024 {
		t.Fatalf("export returned %d, %d bytes, headers %v", rec.Code, rec.Body.Len(), rec.Header())
	}
	t.Logf("downloaded %d bytes across %d audit rows", rec.Body.Len(), rowCount)
	rows, err := csv.NewReader(rec.Body).ReadAll()
	if err != nil || len(rows) != rowCount+1 {
		t.Fatalf("invalid CSV: %d rows, %v", len(rows), err)
	}
	for index, row := range rows[1:] {
		if !strings.Contains(row[6], `"private_key":"[REDACTED]"`) || row[8] != "'=1+1" {
			t.Fatalf("row %d is missing redaction or formula protection", index+1)
		}
	}
}

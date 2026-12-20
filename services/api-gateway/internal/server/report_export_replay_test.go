package server

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/logger"
)

type reportExportReplayAuth struct {
	*auth.MemoryStore
	archived bool
}

func (s *reportExportReplayAuth) IsExamArchived(context.Context, string, string) (bool, error) {
	return s.archived, nil
}

type reportExportReplayStore struct {
	*idempotency.MemoryStore
	legacyKey string
	hash      string
}

func (s *reportExportReplayStore) Begin(ctx context.Context, input idempotency.BeginInput) (idempotency.Record, bool, error) {
	s.hash = input.RequestHash
	return s.MemoryStore.Begin(ctx, input)
}

func (s *reportExportReplayStore) Complete(ctx context.Context, input idempotency.BeginInput, status int, headers map[string]string, body []byte) error {
	if input.Key == s.legacyKey {
		// 模拟升级前传输层只保存 CSV 与公共响应头。
		delete(headers, "Content-Disposition")
		delete(headers, "X-EduGrade-Report-ID")
	}
	return s.MemoryStore.Complete(ctx, input, status, headers, body)
}

func TestSynchronousReportExportReplayPreservesCSVAndCurrentAuthorization(t *testing.T) {
	const examID, schoolID, token = "exam-1", "synthetic-school", "report-export-replay-session"
	const previousKey, currentKey = "old-report-export", "new-report-export"
	stores := NewMemoryApplicationStores()
	identities := &reportExportReplayAuth{MemoryStore: auth.NewMemoryStore()}
	receipts := &reportExportReplayStore{MemoryStore: idempotency.NewMemoryStore(), legacyKey: previousKey}
	reports := seededRouteReportStore()
	stores.Identity.Auth, stores.Idempotency, stores.Release.Report = identities, receipts, reports
	user := auth.UserWithPassword{User: auth.User{
		ID: reportTeacherID, TenantID: reportTenantID, Username: "synthetic-report-manager", Status: "active",
		Roles: []string{"school_admin"}, Permissions: []string{"report:export", "report:read"},
		DataScope: map[string]any{"school_admin": map[string]any{"scope": "school", "school_id": schoolID}},
	}, SchoolID: schoolID}
	identities.AddUser(user)
	if _, err := identities.CreateSession(t.Context(), auth.CreateSessionInput{
		TenantID: reportTenantID, UserID: reportTeacherID, TokenHash: auth.HashToken(token), ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	boundary := auth.ResourceBoundary{TenantID: reportTenantID, SchoolID: schoolID, ExamID: examID}
	identities.AddResourceBoundary("exam", examID, boundary)
	router := func(writeV2 bool) http.Handler {
		cfg := config.Config{Service: config.ServiceConfig{Name: "synchronous-report-export-replay", Environment: "test"}}
		cfg.Security.ResourceHashV2 = writeV2
		return NewRouterWithApplicationStores(cfg, logger.New(io.Discard, "error"), nil, files.NewMemoryObjectStorage(), stores)
	}
	v1, v2 := router(false), router(true)
	post := func(router http.Handler, key string, status int, replay bool) *httptest.ResponseRecorder {
		t.Helper()
		req := reportAuthedRequest(http.MethodPost, "/api/v1/exams/"+examID+"/reports/export", "", token)
		req.Header.Set(idempotency.Header, key)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if gotReplay := rec.Header().Get("Idempotency-Replayed") == "true"; rec.Code != status || gotReplay != replay {
			t.Fatalf("key %q: status=%d replay=%t, want status=%d replay=%t", key, rec.Code, gotReplay, status, replay)
		}
		return rec
	}
	assertCSV := func(first, replay *httptest.ResponseRecorder) {
		t.Helper()
		if !bytes.HasPrefix(first.Body.Bytes(), []byte("section,key,value,watermark\n")) ||
			!bytes.Equal(first.Body.Bytes(), replay.Body.Bytes()) {
			t.Fatal("replay changed the exported CSV bytes")
		}
		if first.Header().Get("Content-Type") != "text/csv; charset=utf-8" ||
			replay.Header().Get("Content-Type") != first.Header().Get("Content-Type") {
			t.Fatal("replay changed the CSV media type")
		}
		watermark := first.Header().Get("X-EduGrade-Watermark")
		if watermark == "" || !bytes.Contains(first.Body.Bytes(), []byte(watermark)) ||
			replay.Header().Get("X-EduGrade-Watermark") != watermark {
			t.Fatal("replay changed the export watermark")
		}
	}

	previous := post(v1, previousKey, http.StatusOK, false)
	if len(receipts.hash) != 64 || strings.HasPrefix(receipts.hash, "v2:") {
		t.Fatal("disabled resource fingerprint should write v1")
	}
	previousReplay := post(v2, previousKey, http.StatusOK, true)
	assertCSV(previous, previousReplay)
	for _, header := range []string{"Content-Disposition", "X-EduGrade-Report-ID"} {
		if previous.Header().Get(header) == "" || previousReplay.Header().Get(header) != "" {
			t.Fatalf("historical replay unexpectedly reconstructed %s", header)
		}
	}

	current := post(v2, currentKey, http.StatusOK, false)
	if !strings.HasPrefix(receipts.hash, "v2:") {
		t.Fatal("enabled resource fingerprint should write v2")
	}
	if current.Header().Get("Content-Disposition") != `attachment; filename="exam-exam-1-report.csv"` ||
		current.Header().Get("X-EduGrade-Report-ID") == "" {
		t.Fatal("first export response must name both the file and report")
	}
	for _, router := range []http.Handler{v2, v1} {
		replay := post(router, currentKey, http.StatusOK, true)
		assertCSV(current, replay)
		for _, header := range []string{"Content-Disposition", "X-EduGrade-Report-ID"} {
			if replay.Header().Get(header) != current.Header().Get(header) {
				t.Fatalf("replay changed %s", header)
			}
		}
	}

	// report:read 会改变导出内容。只撤销该权限时，仍能发起导出，但旧键必须冲突。
	user.Permissions = []string{"report:export"}
	identities.AddUser(user)
	if got := post(v2, currentKey, http.StatusConflict, false).Header().Get(httpx.ErrorCodeHeader); got != "idempotency_key_reused_with_different_request" {
		t.Fatalf("audience change returned %q", got)
	}
	user.Permissions = []string{"report:read"}
	identities.AddUser(user)
	if got := post(v2, currentKey, http.StatusForbidden, false).Header().Get(httpx.ErrorCodeHeader); got != "forbidden" {
		t.Fatalf("export permission revocation returned %q", got)
	}
	user.Permissions = []string{"report:export", "report:read"}
	identities.AddUser(user)
	identities.archived = true
	if got := post(v2, currentKey, http.StatusConflict, false).Header().Get(httpx.ErrorCodeHeader); got != "exam_archived" {
		t.Fatalf("exam archival returned %q", got)
	}
	identities.archived = false
	boundary.SchoolID = "other-school"
	identities.AddResourceBoundary("exam", examID, boundary)
	if got := post(v2, currentKey, http.StatusForbidden, false).Header().Get(httpx.ErrorCodeHeader); got != "access_scope_forbidden" {
		t.Fatalf("school boundary change returned %q", got)
	}
	if reports.ExportCount() != 2 {
		t.Fatalf("expected only two initial exports, got %d", reports.ExportCount())
	}
}

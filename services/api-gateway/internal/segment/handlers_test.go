package segment_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/segment"
	"edugrade-enterprise/services/api-gateway/internal/server"
	"edugrade-enterprise/services/api-gateway/internal/submission"
)

const tenantID = "00000000-0000-0000-0000-000000000002"
const userID = "00000000-0000-0000-0000-000000000501"

func TestSegmentStoreIdempotentAndManualUpdate(t *testing.T) {
	authStore := authStoreWithPermissions(t, []string{"segment:manage"})
	submissionStore := submission.NewMemoryStore()
	item := readySubmission(t, submissionStore)
	pages, err := submissionStore.ListPages(context.Background(), tenantID, item.ID)
	if err != nil || len(pages) != 1 {
		t.Fatalf("submission pages = %#v, %v", pages, err)
	}
	segmentStore := segment.NewMemoryStore()
	router := testRouter(authStore, submissionStore, segmentStore, nil)
	token := login(t, router)

	// 直接写入测试题块，覆盖存储的重复保护和现行人工更正接口。
	input := segment.CreateSegmentInput{
		TenantID: tenantID, SubmissionID: item.ID, SubmissionPageID: pages[0].ID,
		QuestionID: "question-1", QuestionNo: "Q1", BBox: []float64{10, 20, 100, 40},
		Source: "configured_answer_area", Status: "generated",
	}
	segments, err := segmentStore.CreateSegments(t.Context(), []segment.CreateSegmentInput{input})
	if err != nil || len(segments) != 1 {
		t.Fatalf("create segment = %#v, %v", segments, err)
	}
	segmentID := segments[0].ID
	replayed, err := segmentStore.CreateSegments(t.Context(), []segment.CreateSegmentInput{input})
	if err != nil || len(replayed) != 1 || replayed[0].ID != segmentID {
		t.Fatalf("repeat create must return original segment %s, got %#v, %v", segmentID, replayed, err)
	}

	req := authedRequest(http.MethodPatch, "/api/v1/answer-segments/"+segmentID, bytes.NewBufferString(`{"bbox":[11,21,101,41],"status":"accepted","review_notes":"aligned manually"}`), token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"accepted"`) || !strings.Contains(rec.Body.String(), `"source":"manual"`) {
		t.Fatalf("update expected accepted manual segment, got %d %s", rec.Code, rec.Body.String())
	}

	req = authedRequest(http.MethodGet, "/api/v1/submissions/"+item.ID+"/answer-segments", nil, token)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Count(rec.Body.String(), `"question_no"`) != 1 {
		t.Fatalf("list expected one segment, got %d %s", rec.Code, rec.Body.String())
	}
	assertAuditAction(t, authStore, "segment.updated")
}

func TestLegacySegmentGenerationGoneWithoutWriteOrReplay(t *testing.T) {
	authStore := authStoreWithPermissions(t, []string{"segment:manage"})
	submissionStore := submission.NewMemoryStore()
	ready := readySubmission(t, submissionStore)
	pending, err := submissionStore.Create(t.Context(), tenantID, "exam-pending", userID, submission.CreateSubmissionInput{
		SourceType: "scanner_upload", ExpectedPageCount: 1,
	})
	if err != nil {
		t.Fatalf("create pending submission: %v", err)
	}
	segmentStore := segment.NewMemoryStore()
	receipts := &legacyGenerateReceiptProbe{Store: idempotency.NewMemoryStore()}
	// 模拟归档考试，再经真实路由组合验证兼容响应，防止恢复归档写入或者吞掉 410。
	for _, item := range []submission.Submission{ready, pending} {
		authStore.AddResourceBoundary("submission", item.ID, auth.ResourceBoundary{TenantID: tenantID, ExamID: item.ExamID, SchoolID: "school-1"})
	}
	archived := &legacyGenerateArchiveProbe{MemoryStore: authStore}
	router := testRouter(archived, submissionStore, segmentStore, receipts)
	token := login(t, router)

	for _, item := range []submission.Submission{ready, pending} {
		for _, key := range []string{"", "legacy-segment-command"} {
			req := authedRequest(http.MethodPost, "/api/v1/submissions/"+item.ID+"/segment-answers", nil, token)
			if key != "" {
				req.Header.Set(idempotency.Header, key)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusGone || rec.Header().Get("X-EduGrade-Error-Code") != "legacy_segment_generation_retired" {
				t.Fatalf("retired request for status %s and key %q = %d %s", item.Status, key, rec.Code, rec.Body.String())
			}
			wantLink := `</api/v1/exams/` + item.ExamID + `/capture-batches>; rel="successor-version"`
			if rec.Header().Get("Deprecation") != "true" || rec.Header().Get("Link") != wantLink ||
				rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("missing retirement response headers: %#v", rec.Header())
			}
		}
		segments, err := segmentStore.ListBySubmission(t.Context(), tenantID, item.ID)
		if err != nil || len(segments) != 0 {
			t.Fatalf("retired request affected segments: %v, %v", segments, err)
		}
	}
	if receipts.lookups != 0 {
		t.Fatalf("retired route must not consult old success receipts, got %d lookups", receipts.lookups)
	}
	if archived.lookups != 4 {
		t.Fatalf("retired route must resolve a live exam once per request, got %d archive lookups", archived.lookups)
	}
	for _, event := range authStore.Audits() {
		if event.Action == "segment.generated" {
			t.Fatalf("retired route emitted generation audit: %#v", event)
		}
	}
}

func TestLegacySegmentGenerationChecksAccessBeforeReturningMigrationLink(t *testing.T) {
	submissionStore := submission.NewMemoryStore()
	item := readySubmission(t, submissionStore)
	withoutPermission := authStoreWithPermissions(t, []string{"system:read"})
	withPermission := authStoreWithPermissions(t, []string{"segment:manage"})
	withPermission.AddResourceBoundary("submission", "other-tenant-submission", auth.ResourceBoundary{
		TenantID: "other-tenant", ExamID: "other-tenant-exam",
	})
	for _, tc := range []struct {
		name     string
		store    *auth.MemoryStore
		subID    string
		hasToken bool
		want     int
	}{
		{"anonymous", withPermission, item.ID, false, http.StatusUnauthorized},
		{"permission denied", withoutPermission, item.ID, true, http.StatusForbidden},
		{"missing", withPermission, "missing", true, http.StatusNotFound},
		{"other tenant", withPermission, "other-tenant-submission", true, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := testRouter(tc.store, submissionStore, segment.NewMemoryStore(), nil)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/submissions/"+tc.subID+"/segment-answers", nil)
			if tc.hasToken {
				req.Header.Set("Authorization", "Bearer "+login(t, router))
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.want || rec.Header().Get("Link") != "" {
				t.Fatalf("access check = %d %s, headers %#v, want %d and no link", rec.Code, rec.Body.String(), rec.Header(), tc.want)
			}
		})
	}
}

type legacyGenerateReceiptProbe struct {
	idempotency.Store
	lookups int
}

type legacyGenerateArchiveProbe struct {
	*auth.MemoryStore
	lookups int
}

func (s *legacyGenerateArchiveProbe) IsExamArchived(context.Context, string, string) (bool, error) {
	s.lookups++
	return true, nil
}

func (s *legacyGenerateReceiptProbe) Begin(context.Context, idempotency.BeginInput) (idempotency.Record, bool, error) {
	s.lookups++
	return idempotency.Record{
		State: "completed", ResponseStatus: http.StatusOK, ResponseBody: []byte(`{"result":{"valid":true}}`),
	}, false, nil
}

func TestSegmentImageRequiresCacheRevalidation(t *testing.T) {
	fileStore := files.NewMemoryStore()
	asset, err := fileStore.Create(context.Background(), files.CreateAssetInput{
		TenantID:      tenantID,
		ExamID:        "exam-1",
		OwnerType:     "answer_segment_crop",
		OwnerID:       "registration-1",
		OriginalName:  "q1-crop.png",
		ContentType:   "image/png",
		SizeBytes:     3,
		HashSHA256:    "crop-hash",
		StorageBucket: "answers",
		StorageKey:    "q1-crop.png",
	})
	if err != nil {
		t.Fatalf("create crop asset: %v", err)
	}
	store := evidenceStore{evidence: segment.SegmentEvidence{
		SegmentID:          "segment-1",
		ExamID:             "exam-1",
		RegistrationRunID:  "registration-1",
		CropFileAssetID:    asset.ID,
		CropSHA256:         "crop-hash",
		ProcessingStatus:   "completed",
		RegistrationStatus: "completed",
	}}
	handler := segment.NewHandler(store, nil, auth.NewMemoryStore(), fileStore, files.NewMemoryObjectStorage())
	req := httptest.NewRequest(http.MethodHead, "/api/v1/answer-segments/segment-1/image", nil)
	req.SetPathValue("id", "segment-1")
	req = req.WithContext(auth.WithUser(req.Context(), auth.User{ID: userID, TenantID: tenantID}))
	rec := httptest.NewRecorder()

	handler.GetImage(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, no-cache" {
		t.Fatalf("Cache-Control = %q, want private revalidation", got)
	}
}

type evidenceStore struct {
	evidence segment.SegmentEvidence
}

func (s evidenceStore) CreateSegments(context.Context, []segment.CreateSegmentInput) ([]segment.Segment, error) {
	return nil, segment.ErrNotFound
}

func (s evidenceStore) ListBySubmission(context.Context, string, string) ([]segment.Segment, error) {
	return nil, segment.ErrNotFound
}

func (s evidenceStore) Update(context.Context, string, string, string, segment.UpdateSegmentInput) (segment.Segment, error) {
	return segment.Segment{}, segment.ErrNotFound
}

func (s evidenceStore) GetEvidence(_ context.Context, tenantID string, id string) (segment.SegmentEvidence, error) {
	if tenantID != s.evidenceTenantID() || id != s.evidence.SegmentID {
		return segment.SegmentEvidence{}, segment.ErrNotFound
	}
	return s.evidence, nil
}

func (s evidenceStore) evidenceTenantID() string {
	return tenantID
}

func testRouter(authStore auth.Store, submissionStore submission.Store, segmentStore segment.Store, receipts idempotency.Store) http.Handler {
	cfg := config.Config{
		// 用生产配置启用命令防重策略，验证历史调用缺键时仍能得到退役理由。
		Service: config.ServiceConfig{Name: "test", Environment: "production", ReadinessTimeout: time.Millisecond},
		Auth:    config.AuthConfig{SessionTTL: time.Hour},
	}
	return server.NewMemoryRouter(cfg, logger.New(io.Discard, "error"), nil, files.NewMemoryObjectStorage(), func(stores *server.ApplicationStores) {
		stores.Identity.Auth = authStore
		stores.Exam.Submissions = submissionStore
		stores.Exam.Segments = segmentStore
		if receipts != nil {
			stores.Idempotency = receipts
		}
	})
}

func authStoreWithPermissions(t *testing.T, permissions []string) *auth.MemoryStore {
	t.Helper()
	hash, err := auth.HashPassword("ChangeMe123!")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	store := auth.NewMemoryStore()
	store.AddUser(auth.UserWithPassword{
		User: auth.User{
			ID:          userID,
			TenantID:    tenantID,
			TenantCode:  "demo",
			Username:    "segment_admin",
			DisplayName: "Segment Admin",
			Status:      "active",
			Roles:       []string{"teacher"},
			Permissions: permissions,
			DataScope:   map[string]any{"scope": "school", "synthetic": true},
		},
		PasswordHash: hash,
	})
	return store
}

func login(t *testing.T, router http.Handler) string {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"tenant_code": "demo", "username": "segment_admin", "password": "ChangeMe123!"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token", bytes.NewReader(raw))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	var response struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return response.AccessToken
}

func readySubmission(t *testing.T, store submission.Store) submission.Submission {
	t.Helper()
	ctx := context.Background()
	item, err := store.Create(ctx, tenantID, "exam-1", userID, submission.CreateSubmissionInput{SourceType: "scanner_upload", ExpectedPageCount: 1})
	if err != nil {
		t.Fatalf("create submission: %v", err)
	}
	page, err := store.AddPage(ctx, tenantID, item.ID, userID, submission.AddPageInput{FileAssetID: "file-1", PageNo: 1})
	if err != nil {
		t.Fatalf("add page: %v", err)
	}
	if _, err := store.RunQualityCheck(ctx, tenantID, item.ID, userID); err != nil {
		t.Fatalf("collection integrity check: %v", err)
	}
	if _, err := store.ApplyPageQualityResult(ctx, tenantID, submission.ApplyPageQualityInput{
		SubmissionID:          item.ID,
		PageID:                page.ID,
		LatestQualityRunID:    "quality-run-1",
		NormalizedFileAssetID: "normalized-file-1",
		QualityStatus:         "passed",
	}); err != nil {
		t.Fatalf("page image quality result: %v", err)
	}
	out, err := store.UpdateStatus(ctx, tenantID, item.ID, userID, "ready_for_ocr", item.Revision)
	if err != nil {
		t.Fatalf("ready status: %v", err)
	}
	return out
}

func authedRequest(method string, path string, body *bytes.Buffer, token string) *http.Request {
	var reader io.Reader
	if body != nil {
		reader = body
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}

func assertAuditAction(t *testing.T, store *auth.MemoryStore, action string) {
	t.Helper()
	for _, audit := range store.Audits() {
		if audit.Action == action {
			return
		}
	}
	t.Fatalf("missing audit action %s in %#v", action, store.Audits())
}

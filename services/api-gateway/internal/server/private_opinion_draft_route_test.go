package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/appeal"
	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/opiniondraft"
	"edugrade-enterprise/services/api-gateway/internal/review"
)

type privateDraftAppealRecords struct{ appeal.Store }

func (s *privateDraftAppealRecords) GetAppeal(_ context.Context, tenantID, id string) (appeal.Appeal, error) {
	if tenantID != "tenant" || id != "record" {
		return appeal.Appeal{}, appeal.ErrNotFound
	}
	return appeal.Appeal{ID: id, ExamID: "exam", SubmissionGradeID: "grade", AssignedTo: "teacher", Status: "under_review", Revision: 1}, nil
}

type privateDraftQuestionAppealRecords struct {
	appeal.PublishedQuestionAppealStore
}

func (s *privateDraftQuestionAppealRecords) GetPublishedQuestionAppeal(_ context.Context, tenantID, id string) (appeal.PublishedQuestionAppeal, error) {
	if tenantID != "tenant" || id != "record" {
		return appeal.PublishedQuestionAppeal{}, appeal.ErrNotFound
	}
	return appeal.PublishedQuestionAppeal{ID: id, SourceReleaseID: "release", AssignedTo: "teacher", Status: "under_review", Revision: 1}, nil
}

type privateDraftArbitrationRecords struct{ review.Store }

func (s *privateDraftArbitrationRecords) GetArbitrationTask(_ context.Context, tenantID, id string) (review.ArbitrationTask, error) {
	if tenantID != "tenant" || id != "record" {
		return review.ArbitrationTask{}, review.ErrNotFound
	}
	return review.ArbitrationTask{ID: id, ExamID: "exam", QuestionID: "question", AssignedTo: "teacher", Status: "assigned", Revision: 1}, nil
}

// 业务读取使用最小替身，预存正文只放入依赖图指定的私稿存储；三个入口均不得另建内存副本。
func TestPrivateOpinionDraftModulesUseConfiguredStorage(t *testing.T) {
	for _, configured := range []bool{true, false} {
		t.Run(fmt.Sprintf("configured=%t", configured), func(t *testing.T) {
			stores := NewMemoryApplicationStores()
			stores.Release.Appeal = &privateDraftAppealRecords{stores.Release.Appeal}
			stores.Release.PublishedQuestionAppeal = &privateDraftQuestionAppealRecords{stores.Release.PublishedQuestionAppeal}
			stores.Grading.Review = &privateDraftArbitrationRecords{stores.Grading.Review}
			if !configured {
				stores.PrivateOpinionDrafts = nil
			}
			modules := NewApplicationModules(ApplicationDependencies{}, stores)
			for _, endpoint := range []struct {
				kind   string
				source string
				field  string
				serve  http.HandlerFunc
			}{
				{kind: "legacy-appeal", source: "exam:grade", field: "reason", serve: modules.Release.AppealHandler.PrivateDraft},
				{kind: "question-appeal", source: "release", field: "reviewOpinion", serve: modules.Release.PublishedQuestionAppealHandler.PrivateDraft},
				{kind: "arbitration", source: "exam:question", field: "reason", serve: modules.Grading.ReviewHandler.PrivateOpinionDraft},
			} {
				t.Run(endpoint.kind, func(t *testing.T) {
					if configured {
						_, err := stores.PrivateOpinionDrafts.Put(t.Context(), "tenant", "teacher", endpoint.kind, "record", 0,
							&opiniondraft.Draft{Source: endpoint.source, SourceRevision: 1, Values: map[string]any{endpoint.field: "configured-store-marker"}, ExpiresAt: time.Now().Add(time.Hour)})
						if err != nil {
							t.Fatal(err)
						}
					}
					request := httptest.NewRequest(http.MethodGet, "/private-draft", nil)
					request.SetPathValue("id", "record")
					request = request.WithContext(auth.WithUser(request.Context(), auth.User{TenantID: "tenant", ID: "teacher", Permissions: []string{"appeal:work", "arbitration:work"}}))
					response := httptest.NewRecorder()
					endpoint.serve(response, request)
					if configured {
						if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "configured-store-marker") {
							t.Fatalf("configured draft storage was bypassed: status=%d body=%s", response.Code, response.Body)
						}
					} else if response.Code != http.StatusServiceUnavailable {
						t.Fatalf("missing draft storage did not fail closed: status=%d body=%s", response.Code, response.Body)
					}
				})
			}
		})
	}
}

// 同一个写请求在改派后必须重新核验资源，不能从通用收据重放已失去权限的私有正文。
func TestPrivateOpinionDraftRoutesDoNotCacheSensitiveReceipts(t *testing.T) {
	stores := NewMemoryApplicationStores()
	identities := stores.Identity.Auth.(*auth.MemoryStore)
	user := auth.UserWithPassword{User: auth.User{ID: "teacher", TenantID: "tenant", Username: "teacher", Status: "active",
		Roles: []string{"teacher"}, Permissions: []string{"appeal:work"},
		DataScope: map[string]any{"teacher": map[string]any{"scope": "exam_task"}}}, SchoolID: "school", SecurityEpoch: 1}
	backendRegressionSession(t, identities, user, "draft-session")
	appeals := stores.Release.Appeal.(*appeal.MemoryStore)
	appeals.AddSubmissionGrade(appeal.SubmissionGradeSeed{ID: "grade", SchoolID: "school", ExamID: "exam", SubmissionID: "submission", StudentID: "student", Status: "published", Locked: true})
	item, err := appeals.CreateAppeal(t.Context(), "tenant", "student", appeal.CreateAppealInput{ExamID: "exam", StudentID: "student", TargetType: "exam", Reason: "合成申请"})
	if err != nil {
		t.Fatal(err)
	}
	item, err = appeals.AssignAppeal(t.Context(), "tenant", item.ID, "admin", appeal.AssignAppealInput{AssignedTo: "teacher", ExpectedRevision: item.Revision})
	if err != nil {
		t.Fatal(err)
	}
	identities.AddResourceBoundary("appeal", item.ID, auth.ResourceBoundary{TenantID: "tenant", SchoolID: "school", ExamID: "exam", AssignedTo: "teacher"})
	receipts := &assistantRouteIdempotencyStore{Store: stores.Idempotency}
	stores.Idempotency = receipts
	router := NewRouterWithApplicationStores(backendRegressionConfig(), logger.New(io.Discard, "error"), nil, nil, stores)
	path := "/api/v1/appeals/" + item.ID + "/private-draft"
	request := func(method, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer draft-session")
		req.Header.Set("Idempotency-Key", "same-private-command")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	read := request(http.MethodGet, "")
	var record opiniondraft.Record
	if read.Code != http.StatusOK {
		t.Fatalf("read=%d %s", read.Code, read.Body)
	}
	if err := json.Unmarshal(read.Body.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"source":%q,"source_revision":%d,"expected_revision":0,"values":{"reason":"仅本人可见的合成意见"}}`, record.Source, record.SourceRevision)
	first := request(http.MethodPut, body)
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), "仅本人可见") || first.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("save=%d %s", first.Code, first.Body)
	}
	stored, err := stores.PrivateOpinionDrafts.Get(t.Context(), "tenant", "teacher", "legacy-appeal", item.ID)
	if err != nil || stored.Revision != 1 || stored.Draft == nil || stored.Draft.Values["reason"] != "仅本人可见的合成意见" {
		t.Fatalf("route did not save the draft in the configured store: %+v, %v", stored, err)
	}
	// 相同键不替代草稿 CAS：旧修订重试应冲突，且不返回旧正文。
	stale := request(http.MethodPut, body)
	if stale.Code != http.StatusConflict || strings.Contains(stale.Body.String(), "仅本人可见") {
		t.Fatalf("stale=%d %s", stale.Code, stale.Body)
	}
	_, err = appeals.AssignAppeal(context.Background(), "tenant", item.ID, "admin", appeal.AssignAppealInput{AssignedTo: "other-teacher", ExpectedRevision: item.Revision})
	if err != nil {
		t.Fatal(err)
	}
	// 保留改派前的边界夹具，模拟权限检查后发生改派，处理器仍须用当前分派拒绝读取正文。
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		denied := request(method, body)
		if denied.Code != http.StatusForbidden || strings.Contains(denied.Body.String(), "仅本人可见") || denied.Header().Get("Idempotency-Replayed") == "true" {
			t.Fatalf("reassigned %s=%d %s", method, denied.Code, denied.Body)
		}
	}
	if receipts.begins.Load() != 0 {
		t.Fatalf("private draft entered generic receipt storage %d times", receipts.begins.Load())
	}
}

func TestPrivateOpinionDraftRoutesRequireAuthentication(t *testing.T) {
	router := NewRouterWithApplicationStores(backendRegressionConfig(), logger.New(io.Discard, "error"), nil, nil, NewMemoryApplicationStores())
	for _, kind := range []string{"appeals", "question-appeals", "arbitration-tasks"} {
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/"+kind+"/record/private-draft", strings.NewReader(`{}`)))
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s=%d %s", method, kind, rec.Code, rec.Body)
			}
		}
	}
}

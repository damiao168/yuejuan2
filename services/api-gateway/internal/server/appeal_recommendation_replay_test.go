package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	appealpkg "edugrade-enterprise/services/api-gateway/internal/appeal"
	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/logger"
)

type appealReplayBoundaries struct {
	*auth.MemoryStore
	lookups int
}

func (s *appealReplayBoundaries) ResolveResourceBoundary(ctx context.Context, scope auth.AccessScope, kind, id string) (auth.ResourceBoundary, error) {
	s.lookups++
	return s.MemoryStore.ResolveResourceBoundary(ctx, scope, kind, id)
}

func TestAppealRecommendationReplayRequiresCurrentAssignee(t *testing.T) {
	const actorID, schoolID, session = "synthetic-manager", "synthetic-school", "synthetic-appeal-replay"
	stores := NewMemoryApplicationStores()
	identities := &appealReplayBoundaries{MemoryStore: auth.NewMemoryStore()}
	appeals := seededRouteAppealStore()
	stores.Identity.Auth, stores.Release.Appeal = identities, appeals
	identities.AddUser(auth.UserWithPassword{User: auth.User{
		ID: actorID, TenantID: appealTenantID, Username: "synthetic-manager", Status: "active",
		Roles: []string{"school_admin", "teacher"}, Permissions: []string{"appeal:work"},
		DataScope: map[string]any{
			"school_admin": map[string]any{"scope": "school", "school_id": schoolID},
			"teacher":      map[string]any{"scope": "exam_task"},
		},
	}, SchoolID: schoolID})
	if _, err := identities.CreateSession(t.Context(), auth.CreateSessionInput{
		TenantID: appealTenantID, UserID: actorID, TokenHash: auth.HashToken(session), ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	item, err := appeals.CreateAppeal(t.Context(), appealTenantID, appealStudentUserID, appealpkg.CreateAppealInput{
		ExamID: "exam-1", StudentID: "student-1", TargetType: "exam", Reason: "synthetic appeal",
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err = appeals.AssignAppeal(t.Context(), appealTenantID, item.ID, actorID, appealpkg.AssignAppealInput{
		AssignedTo: actorID, ExpectedRevision: item.Revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	boundary := auth.ResourceBoundary{
		TenantID: appealTenantID, SchoolID: schoolID, ExamID: item.ExamID, StudentID: item.StudentID,
		SubmissionID: item.SubmissionID, AssignedTo: item.AssignedTo,
	}
	identities.AddResourceBoundary("appeal", item.ID, boundary)
	cfg := config.Config{Service: config.ServiceConfig{Name: "appeal-recommendation-replay", Environment: "test"}}
	router := NewRouterWithApplicationStores(cfg, logger.New(io.Discard, "error"), nil, files.NewMemoryObjectStorage(), stores)
	path := "/api/v1/appeals/" + item.ID + "/recommendation"
	post := func(key, body string, status int, replay bool) *httptest.ResponseRecorder {
		t.Helper()
		priorLookups := identities.lookups
		req := appealAuthedRequest(http.MethodPost, path, body, session)
		req.Header.Set(idempotency.Header, key)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if gotReplay := rec.Header().Get("Idempotency-Replayed") == "true"; rec.Code != status || gotReplay != replay {
			t.Fatalf("key %q: status=%d replay=%t, want status=%d replay=%t", key, rec.Code, gotReplay, status, replay)
		}
		if lookups := identities.lookups - priorLookups; lookups != 1 {
			t.Fatalf("key %q: resource lookups=%d, want 1", key, lookups)
		}
		return rec
	}

	const key, valid = "recommendation", `{"recommendation":"accept","reason":"synthetic recommendation","expected_revision":2}`
	const invalidKey, invalid = "invalid-recommendation", `{"recommendation":"invalid","reason":"synthetic validation","expected_revision":2}`
	invalidReceipt := post(invalidKey, invalid, http.StatusBadRequest, false)
	original := post(key, valid, http.StatusOK, false)
	if receipt := post(key, valid, http.StatusOK, true); receipt.Body.String() != original.Body.String() {
		t.Fatal("the current assignee should receive the original receipt")
	}
	current, err := appeals.GetAppeal(t.Context(), appealTenantID, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	reassigned, err := appeals.AssignAppeal(t.Context(), appealTenantID, item.ID, actorID, appealpkg.AssignAppealInput{
		AssignedTo: "synthetic-other-teacher", ExpectedRevision: current.Revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 改派只更新业务归属，原账号仍通过本校资源与 appeal:work 门禁。
	boundary.AssignedTo = reassigned.AssignedTo
	identities.AddResourceBoundary("appeal", item.ID, boundary)

	denied := post(key, valid, http.StatusForbidden, false)
	freshDenied := post("new-recommendation", valid, http.StatusForbidden, false)
	if denied.Header().Get(httpx.ErrorCodeHeader) != "appeal_action_forbidden" ||
		freshDenied.Header().Get(httpx.ErrorCodeHeader) != "appeal_action_forbidden" {
		t.Fatal("replayed and fresh recommendations should return the same authorization error")
	}
	if receipt := post(invalidKey, invalid, http.StatusBadRequest, true); receipt.Body.String() != invalidReceipt.Body.String() {
		t.Fatal("replay should preserve an earlier input validation error")
	}
	post("new-invalid-recommendation", invalid, http.StatusBadRequest, false)
	current, err = appeals.GetAppeal(t.Context(), appealTenantID, item.ID)
	if err != nil || current.AssignedTo != reassigned.AssignedTo || current.Revision != reassigned.Revision {
		t.Fatalf("denied and invalid retries changed the reassigned appeal: %+v, err=%v", current, err)
	}
}

package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/exam"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/org"
	"edugrade-enterprise/services/api-gateway/internal/paper"
)

type accountSessionsScopeTestStore struct {
	*auth.MemoryStore
	scopeLookups int
}

func (s *accountSessionsScopeTestStore) ResolveAccessScope(ctx context.Context, user auth.User) (auth.AccessScope, error) {
	s.scopeLookups++
	return s.MemoryStore.ResolveAccessScope(ctx, user)
}

func TestAccountSessionsSkipScopeAndUseLiveIdentity(t *testing.T) {
	store := &accountSessionsScopeTestStore{MemoryStore: auth.NewMemoryStore()}
	router := NewRouter(testConfig(), logger.New(io.Discard, "error"), nil, store, org.NewMemoryStore(), exam.NewMemoryStore(), paper.NewMemoryStore())
	account := auth.UserWithPassword{User: auth.User{
		TenantID: "tenant-1", TenantCode: "demo", ID: "user-1", Username: "teacher", Status: "active",
		Roles: []string{"teacher"}, DataScope: map[string]any{"scope": "exam_task"},
	}}
	other := auth.UserWithPassword{User: auth.User{
		TenantID: "tenant-1", TenantCode: "demo", ID: "user-2", Username: "other", Status: "active",
	}}
	store.AddUser(account)
	store.AddUser(other)
	now := time.Now().UTC()
	createSession := func(user auth.User, token string, expiresAt time.Time) auth.DeviceSession {
		t.Helper()
		session, err := store.CreateSession(t.Context(), auth.CreateSessionInput{
			TenantID: user.TenantID, UserID: user.ID, TokenHash: auth.HashToken(token),
			SessionType: auth.SessionTypePublicDevice, ExpiresAt: expiresAt,
		})
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	const currentToken = "current-public-session"
	current := createSession(account.User, currentToken, now.Add(time.Hour))
	createSession(other.User, "other-public-session", now.Add(time.Hour))
	createSession(account.User, "expired-public-session", now.Add(-time.Minute))

	const path = "/api/v1/auth/sessions"
	assertOwnSession := func() {
		t.Helper()
		response := e2eExpectStatus(t, router, http.MethodGet, path, currentToken, "", http.StatusOK)
		var body struct {
			Sessions []auth.DeviceSession `json:"sessions"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Sessions) != 1 || body.Sessions[0].ID != current.ID || !body.Sessions[0].Current {
			t.Fatalf("expected only the authenticated account's current session, got %+v", body.Sessions)
		}
	}
	assertOwnSession()
	// 列表属于账户本人，撤销角色后仍可查看会话。普通业务路由仍拒绝该账户。
	account.Roles, account.DataScope = nil, nil
	store.AddUser(account)
	assertOwnSession()
	e2eExpectStatus(t, router, http.MethodGet, path, "expired-public-session", "", http.StatusUnauthorized)
	account.MustChangePassword = true
	store.AddUser(account)
	e2eExpectStatus(t, router, http.MethodGet, path, currentToken, "", http.StatusForbidden)
	account.MustChangePassword = false
	store.AddUser(account)
	if updated, err := store.LockSession(t.Context(), account.TenantID, account.ID, auth.HashToken(currentToken), now); err != nil || !updated {
		t.Fatalf("lock public session: updated=%t err=%v", updated, err)
	}
	e2eExpectStatus(t, router, http.MethodGet, path, currentToken, "", http.StatusUnauthorized)
	const revokedToken = "revoked-public-session"
	createSession(account.User, revokedToken, now.Add(time.Hour))
	if err := store.DeleteSession(t.Context(), auth.HashToken(revokedToken), "user_revoked_device"); err != nil {
		t.Fatal(err)
	}
	e2eExpectStatus(t, router, http.MethodGet, path, revokedToken, "", http.StatusUnauthorized)
	if store.scopeLookups != 0 {
		t.Fatalf("account session list queried organization scope %d times", store.scopeLookups)
	}

	const unassignedToken = "unassigned-public-session"
	createSession(account.User, unassignedToken, now.Add(time.Hour))
	e2eExpectStatus(t, router, http.MethodGet, "/api/v1/exams", unassignedToken, "", http.StatusForbidden)
	if store.scopeLookups != 1 {
		t.Fatalf("business route did not resolve its required data scope: %d lookups", store.scopeLookups)
	}
	account.Status = "disabled"
	store.AddUser(account)
	e2eExpectStatus(t, router, http.MethodGet, path, unassignedToken, "", http.StatusUnauthorized)
}

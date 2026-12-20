package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

// PostgreSQL 可以把大写和无连字符的 UUID 转成同一主键，旧文本匹配不会命中这些别名。
// 用空 SQL 脚本检查无效目标在读写账号、替换凭据或切换到公开登录之前就被拒绝。
func TestPostgresAuthRejectsNonCanonicalUUIDsBeforeQuery(t *testing.T) {
	store, script := openAuthBatch49Store(t, nil)
	ctx := t.Context()
	actor := User{ID: "11111111-2222-4333-8444-5555555555cc", TenantID: "11111111-2222-4333-8444-5555555555dd", Roles: []string{"tenant_admin"}}
	scope := AccessScope{TenantID: actor.TenantID, ActorID: actor.ID, TenantWide: true}
	for _, id := range []string{"", "invalid", strings.ToUpper(authSQLTargetID), strings.ReplaceAll(authSQLTargetID, "-", "")} {
		if _, err := store.FindUserByID(ctx, actor.TenantID, id); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("account lookup with %q: %v", id, err)
		}
		if _, err := store.FindUserByID(ctx, id, authSQLTargetID); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("tenant lookup with %q: %v", id, err)
		}
		if _, err := store.CreateActivation(ctx, actor, scope, id, "hash", time.Time{}); !errors.Is(err, ErrManagedUserNotFound) {
			t.Errorf("activation for %q: %v", id, err)
		}
		if _, err := store.CreateRecovery(ctx, actor, scope, id, "hash", time.Time{}); !errors.Is(err, ErrManagedUserNotFound) {
			t.Errorf("recovery for %q: %v", id, err)
		}
		if _, err := store.RevokeManagedUserSessions(ctx, actor, scope, id, "test"); !errors.Is(err, ErrManagedUserNotFound) {
			t.Errorf("session revocation for %q: %v", id, err)
		}
		if _, _, err := store.UpdateManagedUserStatus(ctx, actor, scope, id, "disabled"); !errors.Is(err, ErrManagedUserNotFound) {
			t.Errorf("status for %q: %v", id, err)
		}
		if _, err := store.UpdateManagedUserAccess(ctx, actor, scope, id, UpdateManagedUserAccessInput{RoleCodes: []string{"teacher"}}); !errors.Is(err, ErrManagedUserNotFound) {
			t.Errorf("access for %q: %v", id, err)
		}
		if _, _, err := store.UpdateManagedUserProfile(ctx, actor, scope, id, UpdateManagedUserProfileInput{DisplayName: "Synthetic"}); !errors.Is(err, ErrManagedUserNotFound) {
			t.Errorf("profile for %q: %v", id, err)
		}
	}
	input := authBatch50Input()
	input.SchoolID = strings.ToUpper(authSQLSchoolID)
	if _, err := store.CreateManagedUser(ctx, actor, scope, input, "password-hash"); !errors.Is(err, ErrInvalidRoleBinding) {
		t.Errorf("invalid school binding: %v", err)
	}
	for _, filter := range []ManagedUserFilter{
		{UserID: strings.ToUpper(authSQLTargetID)},
		{UserID: " " + authSQLTargetID},
		{RestrictSchools: true},
		{RestrictSchools: true, SchoolIDs: []string{"invalid", strings.ToUpper(authSQLSchoolID), authSQLSchoolID + "," + authSQLSchoolID}},
	} {
		if users, err := store.ListManagedUsers(ctx, actor.TenantID, filter); err != nil || len(users) != 0 {
			t.Errorf("filter %+v returned %d users: %v", filter, len(users), err)
		}
	}
	assertAuthBatch49Script(t, script, "")
}

func TestPostgresAuthListHandlersRejectNonCanonicalUUIDCursor(t *testing.T) {
	store, script := openAuthBatch49Store(t, nil)
	h := NewHandler(store, time.Hour)
	actor := User{ID: authSQLTargetID, TenantID: PlatformTenantID}
	ctx := WithAccessScope(WithUser(t.Context(), actor), AccessScope{ActorID: actor.ID, TenantID: actor.TenantID, TenantWide: true})
	cursor := pagination.Encode(time.Now(), strings.ToUpper(authSQLTargetID))
	for path, handler := range map[string]http.HandlerFunc{"/api/v1/users": h.ListManagedUsers, "/api/v1/audit-logs": h.ListAudits} {
		req := httptest.NewRequest(http.MethodGet, path+"?cursor="+cursor, nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_pagination") {
			t.Errorf("%s returned %d, body %s", path, rec.Code, rec.Body)
		}
	}
	assertAuthBatch49Script(t, script, "")
}

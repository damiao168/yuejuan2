package auth

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPostgresSessionGrantAggregationReflectsCurrentAuthorization(t *testing.T) {
	// 鉴权函数固定读取 public。使用独立迁移库和低权运行连接，复制表无法验证实际的函数与策略。
	ctx := t.Context()
	db, runtime, _ := sessionTenantRLSFixture(t)

	tenant, actor := uuid.NewString(), uuid.NewString()
	now := time.Now().UTC().Truncate(time.Microsecond)
	token := HashToken(uuid.NewString())
	execAuthScopeFixture(t, ctx, db, "INSERT INTO tenant (id, tenant_id, name, code, status) VALUES ($1,$1,'Test tenant','session-grants','active')", tenant)
	execAuthScopeFixture(t, ctx, db, "INSERT INTO app_user (id, tenant_id, username, display_name, password_hash, status) VALUES ($1,$2,'teacher','Synthetic teacher','unused','active')", actor, tenant)
	execAuthScopeFixture(t, ctx, db, "INSERT INTO auth_session (tenant_id, user_id, token_hash, device_id, device_name, expires_at, last_seen_at, reauthenticated_at) VALUES ($1,$2,$3,'synthetic-device','Test device',$4,$5,$5)", tenant, actor, token, now.Add(time.Hour), now)

	store := NewPostgresStore(runtime)
	read := func() User {
		t.Helper()
		user, err := store.FindUserBySession(ctx, token, now)
		if err != nil || user.ID != actor || user.TenantID != tenant || user.TenantCode != "session-grants" {
			t.Fatalf("session identity = %+v, err = %v", user, err)
		}
		return user
	}
	assertEmptyGrants := func() {
		t.Helper()
		if user := read(); len(user.Roles) != 0 || len(user.Permissions) != 0 || user.DataScope == nil || len(user.DataScope) != 0 {
			t.Fatalf("identity without roles retained grants: %+v", user)
		}
	}
	assertEmptyGrants()

	ownerRole, sharedRole, scopeOnlyRole := uuid.NewString(), uuid.NewString(), uuid.NewString()
	uniquePermission, sharedPermission := uuid.NewString(), uuid.NewString()
	execAuthScopeFixture(t, ctx, db, `
INSERT INTO role (id, tenant_id, code, name, scope_type)
VALUES ($2,$1,'owner','Owner','school'), ($3,$1,'shared','Shared','school'), ($4,$1,'scope_only','Scope only','school')
`, tenant, ownerRole, sharedRole, scopeOnlyRole)
	execAuthScopeFixture(t, ctx, db, `
INSERT INTO user_role (tenant_id, user_id, role_id, data_scope)
VALUES ($1,$2,$3,'{"school_id":"school-a"}'), ($1,$2,$4,'{"assigned":true}'), ($1,$2,$5,'{}')
`, tenant, actor, ownerRole, sharedRole, scopeOnlyRole)
	execAuthScopeFixture(t, ctx, db, `
INSERT INTO permission (id, tenant_id, code, name, resource, action)
VALUES ($2,$1,'exam:manage','Manage exam','exam','manage'), ($3,$1,'exam:read','Read exam','exam','read')
`, tenant, uniquePermission, sharedPermission)
	execAuthScopeFixture(t, ctx, db, `
INSERT INTO role_permission (tenant_id, role_id, permission_id)
VALUES ($1,$2,$4), ($1,$2,$5), ($1,$3,$5)
`, tenant, ownerRole, sharedRole, uniquePermission, sharedPermission)

	// 一项权限可以来自多个角色，只有范围的角色也必须保留；角色数据不能随权限行数重复。
	user := read()
	wantScope := map[string]any{
		"owner":      map[string]any{"school_id": "school-a"},
		"shared":     map[string]any{"assigned": true},
		"scope_only": map[string]any{},
	}
	if !reflect.DeepEqual(user.Roles, []string{"owner", "scope_only", "shared"}) ||
		!reflect.DeepEqual(user.Permissions, []string{"exam:manage", "exam:read"}) ||
		!reflect.DeepEqual(user.DataScope, wantScope) {
		t.Fatalf("aggregated grants = roles %v, permissions %v, scope %v", user.Roles, user.Permissions, user.DataScope)
	}

	// 继续用同一会话读取，分别验证解除权限、停用角色和停用权限都立即生效。
	execAuthScopeFixture(t, ctx, db, "UPDATE role_permission SET deleted_at=$1 WHERE role_id=$2 AND permission_id=$3", now, ownerRole, sharedPermission)
	if user := read(); !reflect.DeepEqual(user.Permissions, []string{"exam:manage", "exam:read"}) {
		t.Fatalf("shared grant removed while still assigned to a second role: %v", user.Permissions)
	}
	execAuthScopeFixture(t, ctx, db, "UPDATE role SET deleted_at=$1 WHERE id=$2", now, sharedRole)
	delete(wantScope, "shared")
	if user := read(); !reflect.DeepEqual(user.Roles, []string{"owner", "scope_only"}) ||
		!reflect.DeepEqual(user.Permissions, []string{"exam:manage"}) || !reflect.DeepEqual(user.DataScope, wantScope) {
		t.Fatalf("deleted role still contributed grants: %+v", user)
	}
	execAuthScopeFixture(t, ctx, db, "UPDATE permission SET deleted_at=$1 WHERE id=$2", now, uniquePermission)
	if user := read(); len(user.Permissions) != 0 || !reflect.DeepEqual(user.DataScope, wantScope) {
		t.Fatalf("deleted permission changed role scope or remained in grants: %+v", user)
	}
	execAuthScopeFixture(t, ctx, db, "UPDATE user_role SET deleted_at=$1 WHERE user_id=$2", now, actor)
	assertEmptyGrants()

	for _, state := range []struct {
		name, deny, restore, id string
	}{
		{"tenant disabled", "UPDATE tenant SET status='disabled' WHERE id=$1", "UPDATE tenant SET status='active' WHERE id=$1", tenant},
		{"tenant deleted", "UPDATE tenant SET deleted_at=now() WHERE id=$1", "UPDATE tenant SET deleted_at=NULL WHERE id=$1", tenant},
		{"user disabled", "UPDATE app_user SET status='disabled' WHERE id=$1", "UPDATE app_user SET status='active' WHERE id=$1", actor},
		{"user deleted", "UPDATE app_user SET deleted_at=now() WHERE id=$1", "UPDATE app_user SET deleted_at=NULL WHERE id=$1", actor},
		{"session expired", "UPDATE auth_session SET expires_at=now()-interval '1 minute' WHERE token_hash=$1", "UPDATE auth_session SET expires_at=now()+interval '1 hour' WHERE token_hash=$1", token},
		{"session revoked", "UPDATE auth_session SET revoked_at=now() WHERE token_hash=$1", "UPDATE auth_session SET revoked_at=NULL WHERE token_hash=$1", token},
		{"session locked", "UPDATE auth_session SET locked_at=now() WHERE token_hash=$1", "UPDATE auth_session SET locked_at=NULL WHERE token_hash=$1", token},
	} {
		t.Run(state.name, func(t *testing.T) {
			execAuthScopeFixture(t, ctx, db, state.deny, state.id)
			if user, err := store.FindUserBySession(ctx, token, now); !errors.Is(err, ErrUnauthenticated) || user.ID != "" {
				t.Fatalf("inactive session returned user=%+v err=%v", user, err)
			}
			user, err := store.FindUserBySessionForReauthentication(ctx, token, now)
			if state.name == "session locked" {
				if err != nil || user.ID != actor {
					t.Fatalf("locked session cannot reauthenticate: user=%+v err=%v", user, err)
				}
			} else if !errors.Is(err, ErrUnauthenticated) || user.ID != "" {
				t.Fatalf("reauthentication accepted inactive identity: user=%+v err=%v", user, err)
			}
			execAuthScopeFixture(t, ctx, db, state.restore, state.id)
		})
	}

	execAuthScopeFixture(t, ctx, db, "UPDATE app_user SET security_epoch=security_epoch+1 WHERE id=$1", actor)
	if user, err := store.FindUserBySession(ctx, token, now); !errors.Is(err, ErrUnauthenticated) || user.ID != "" {
		t.Fatalf("session with obsolete security epoch returned user=%+v err=%v", user, err)
	}
}

package auth

import (
	"context"
	"errors"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

func TestMemoryLoginTenantBoundary(t *testing.T) {
	store := NewMemoryStore()
	store.AddUser(UserWithPassword{User: User{TenantID: "own", TenantCode: "own", ID: "actor", Username: "teacher", Status: "active"}, PasswordHash: "unused"})
	checkLoginTenantBoundary(t, store, "own", "actor", "other")
}

// 账号 ID 和学校代码都不能覆盖已绑定的租户。匿名登录和同租户查询作为正对照。
func checkLoginTenantBoundary(t *testing.T, store interface {
	FindUserByLogin(context.Context, string, string) (UserWithPassword, error)
	FindUserByID(context.Context, string, string) (UserWithPassword, error)
}, tenant, actor, foreign string) {
	t.Helper()
	for _, lookup := range []struct {
		name string
		find func(context.Context, string, string) (UserWithPassword, error)
		key  string
	}{
		{"login", store.FindUserByLogin, "teacher"},
		{"id", store.FindUserByID, actor},
	} {
		t.Run(lookup.name, func(t *testing.T) {
			for _, ctx := range []context.Context{t.Context(), db.WithTenant(t.Context(), tenant)} {
				got, err := lookup.find(ctx, tenant, lookup.key)
				if err != nil || got.TenantID != tenant || got.ID != actor || got.PasswordHash == "" {
					t.Fatalf("missing account for a valid scope: %v", err)
				}
			}
			got, err := lookup.find(db.WithTenant(t.Context(), foreign), tenant, lookup.key)
			if !errors.Is(err, ErrInvalidCredentials) || got.ID != "" || got.PasswordHash != "" || len(got.Permissions) != 0 {
				t.Fatalf("foreign tenant must not recover an account: %v", err)
			}
		})
	}
}

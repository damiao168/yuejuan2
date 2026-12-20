package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

func AuthMiddleware(store Store, options ...HandlerOptions) func(http.Handler) http.Handler {
	return authMiddleware(store, store.ResolveAccessScope, false, false, options...)
}

// ReviewTaskListAuthMiddleware 只供在 SQL 中校验本校或当前分派的复核与仲裁列表使用。
// 对象边界及依赖完整考试、答卷或任务范围的路由须使用 AuthMiddleware。
func ReviewTaskListAuthMiddleware(store Store, options ...HandlerOptions) func(http.Handler) http.Handler {
	resolve := store.ResolveAccessScope
	if scoped, ok := store.(interface {
		ResolveReviewTaskListScope(context.Context, User) (AccessScope, error)
	}); ok {
		resolve = scoped.ResolveReviewTaskListScope
	}
	return authMiddleware(store, resolve, false, false, options...)
}

// AccountAuthMiddleware 只用于账户自身处理器，查询始终绑定已认证租户和用户。尚未分配任务的教师应能修改密码或撤销会话，而不因此获得业务访问权。
func AccountAuthMiddleware(store Store, options ...HandlerOptions) func(http.Handler) http.Handler {
	return authMiddleware(store, store.ResolveAccessScope, true, false, options...)
}

// AccountSessionListAuthMiddleware 只用于本人的设备会话列表。
// 列表按已认证的租户和用户查询，学校和分派范围不会影响会话归属。
func AccountSessionListAuthMiddleware(store Store, options ...HandlerOptions) func(http.Handler) http.Handler {
	return authMiddleware(store, func(_ context.Context, user User) (AccessScope, error) {
		return AccessScope{TenantID: user.TenantID, ActorID: user.ID}, nil
	}, true, false, options...)
}

// ReauthenticationAuthMiddleware 仅允许锁定会话访问重新认证和退出的有限恢复入口。业务处理器始终使用常规中间件，在服务端拒绝锁定会话。
func ReauthenticationAuthMiddleware(store Store, options ...HandlerOptions) func(http.Handler) http.Handler {
	return authMiddleware(store, store.ResolveAccessScope, true, true, options...)
}

type requestAccessScopeResolver func(context.Context, User) (AccessScope, error)

func authMiddleware(store Store, resolve requestAccessScopeResolver, allowMissingDataScope bool, allowLocked bool, options ...HandlerOptions) func(http.Handler) http.Handler {
	cookieName := DefaultSessionCookieName
	if len(options) > 0 && strings.TrimSpace(options[0].CookieName) != "" {
		cookieName = strings.TrimSpace(options[0].CookieName)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := sessionToken(r, cookieName)
			if token == "" {
				httpx.Error(w, r, http.StatusUnauthorized, "unauthenticated", authRequiredMessage)
				return
			}
			var user User
			var err error
			if allowLocked {
				user, err = store.FindUserBySessionForReauthentication(r.Context(), HashToken(token), time.Now().UTC())
			} else {
				user, err = store.FindUserBySession(r.Context(), HashToken(token), time.Now().UTC())
			}
			if err != nil {
				if errors.Is(err, ErrUnauthenticated) {
					httpx.Error(w, r, http.StatusUnauthorized, "unauthenticated", authRequiredMessage)
					return
				}
				httpx.Error(w, r, http.StatusInternalServerError, "auth_lookup_failed", "failed to authenticate request")
				return
			}
			// 初始密码只能完成改密或退出；不能通过直接请求业务接口绕过前端门禁。
			if user.MustChangePassword && !initialPasswordEndpoint(r) {
				httpx.Error(w, r, http.StatusForbidden, "password_change_required", "请先修改初始密码")
				return
			}
			scope, allowed := resolveRequestAccessScope(resolve, w, r, user, allowMissingDataScope)
			if !allowed {
				return
			}
			organizationScope := scope.OrganizationScope()
			user.OrganizationScope = &organizationScope
			ctx := WithAccessScope(WithUser(r.Context(), user), scope)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func resolveRequestAccessScope(resolve requestAccessScopeResolver, w http.ResponseWriter, r *http.Request, user User, allowMissingDataScope bool) (AccessScope, bool) {
	scope, err := resolve(r.Context(), user)
	if err != nil {
		if errors.Is(err, ErrAccessScopeMissing) || errors.Is(err, ErrAccessScopeInvalid) {
			if !allowMissingDataScope {
				httpx.Error(w, r, http.StatusForbidden, "access_scope_missing", "no valid data access scope is assigned")
				return AccessScope{}, false
			}
			// 自账户接口可接受空作用域；解析失败的部分结果必须丢弃，不能扩大访问范围。
			scope = AccessScope{TenantID: user.TenantID, ActorID: user.ID}
		} else {
			httpx.Error(w, r, http.StatusInternalServerError, "access_scope_lookup_failed", "failed to resolve data access scope")
			return AccessScope{}, false
		}
	}
	// 普通业务接口拒绝没有数据范围的人类账户；服务身份仍由工作器专用接口限制。
	if !allowMissingDataScope && !scope.HasDataAccess() && !scope.syntheticUnbounded && !IsServiceUser(user) {
		httpx.Error(w, r, http.StatusForbidden, "access_scope_missing", "no valid data access scope is assigned")
		return AccessScope{}, false
	}
	return scope, true
}

func IsServiceUser(user User) bool {
	for _, role := range user.Roles {
		if role == "page_processing_worker" || strings.HasSuffix(role, "_worker") {
			return true
		}
	}
	return false
}

// RequireServiceUser 将工作器入口与学校人工会话分开；权限码相同也不能领取租户共享队列。
func RequireServiceUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := UserFromContext(r.Context())
		if !ok || WorkerRole(user) == "" {
			httpx.Error(w, r, http.StatusForbidden, "worker_identity_required", "authenticated worker identity is required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireWorkerRole 限制不从任务租约推导身份的专用入口，只接受一个已登记的职责。
func RequireWorkerRole(role string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := UserFromContext(r.Context())
			if !ok || role == "" || WorkerRole(user) != role {
				httpx.Error(w, r, http.StatusForbidden, "worker_identity_required", "authenticated worker role is required")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func sessionToken(r *http.Request, cookieName string) string {
	if token := bearerToken(r); token != "" {
		return token
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cookie.Value)
}

func RequirePermission(permission string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := UserFromContext(r.Context())
			if !ok {
				httpx.Error(w, r, http.StatusUnauthorized, "unauthenticated", authRequiredMessage)
				return
			}
			if HasPermission(user, permission) {
				next.ServeHTTP(w, r)
				return
			}
			httpx.Error(w, r, http.StatusForbidden, "forbidden", "missing permission: "+permission)
		})
	}
}

func RequireAnyPermission(permissions ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := UserFromContext(r.Context())
			if !ok {
				httpx.Error(w, r, http.StatusUnauthorized, "unauthenticated", authRequiredMessage)
				return
			}
			for _, permission := range permissions {
				if HasPermission(user, permission) {
					next.ServeHTTP(w, r)
					return
				}
			}
			httpx.Error(w, r, http.StatusForbidden, "forbidden", "missing required permission")
		})
	}
}

func RequireAnyRole(roles ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := UserFromContext(r.Context())
			if !ok {
				httpx.Error(w, r, http.StatusUnauthorized, "unauthenticated", authRequiredMessage)
				return
			}
			for _, role := range roles {
				if HasRole(user, role) {
					next.ServeHTTP(w, r)
					return
				}
			}
			httpx.Error(w, r, http.StatusForbidden, "forbidden", "missing required role")
		})
	}
}

// RequirePlatformAdmin 拒绝未绑定保留平台租户的角色字符串，使跨租户管理不只依赖分配角色时的校验。
func RequirePlatformAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := UserFromContext(r.Context())
		if !ok {
			httpx.Error(w, r, http.StatusUnauthorized, "unauthenticated", authRequiredMessage)
			return
		}
		if user.TenantID != PlatformTenantID || !HasRole(user, "platform_admin") {
			httpx.Error(w, r, http.StatusForbidden, "forbidden", "platform administrator required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func HasPermission(user User, permission string) bool {
	for _, current := range user.Permissions {
		if current == permission {
			return true
		}
	}
	return false
}

func HasRole(user User, role string) bool {
	for _, current := range user.Roles {
		if current == role {
			return true
		}
	}
	return false
}

func initialPasswordEndpoint(r *http.Request) bool {
	return (r.Method == http.MethodGet && r.URL.Path == "/api/v1/auth/me") ||
		(r.Method == http.MethodPost && (r.URL.Path == "/api/v1/auth/password" || r.URL.Path == "/api/v1/auth/logout"))
}

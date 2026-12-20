package auth

import (
	"errors"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
)

// 风险策略测试也使用真实的一次性授权，避免伪造空挑战绕过绑定校验。
func authorizedMemoryWechatChallenge(t *testing.T, store *MemoryStore, public bool) WechatLoginChallenge {
	t.Helper()
	id, poll, now := pendingMemoryWechatAuthorization(t, store, public)
	ctx := db.WithTenant(t.Context(), "wechat-tenant")
	c, err := store.ConsumeWechatLoginChallenge(ctx, id, poll, now)
	if err != nil || c.authorizedEpoch <= 0 || c.authorizedBinding == "" {
		t.Fatalf("missing authorization snapshot: %v", err)
	}
	return c
}

func pendingMemoryWechatAuthorization(t *testing.T, store *MemoryStore, public bool) (string, string, time.Time) {
	t.Helper()
	id, state, poll := uuid.NewString(), HashToken(uuid.NewString()), HashToken(uuid.NewString())
	now := time.Now().UTC()
	if err := store.CreateWechatLoginChallenge(t.Context(), CreateWechatLoginChallengeInput{
		ID: id, StateHash: state, PollTokenHash: poll, TenantCode: "demo", ExpiresAt: now.Add(time.Minute), PublicDevice: public,
	}); err != nil {
		t.Fatal(err)
	}
	ctx := db.WithTenant(t.Context(), "wechat-tenant")
	if err := store.AuthorizeWechatLoginChallenge(ctx, AuthorizeWechatLoginChallengeInput{
		ID: id, StateHash: state, TenantID: "wechat-tenant", UserID: "wechat-user", AppID: "wx-app-id", UnionID: "union-1", OpenID: "open-1",
	}, now); err != nil {
		t.Fatal(err)
	}
	return id, poll, now
}

func TestWechatSingleAliasRebindRevokesWholeBinding(t *testing.T) {
	for _, alias := range []string{"open", "union"} {
		t.Run(alias, func(t *testing.T) {
			_, store := wechatTestHandler(t)
			ctx := db.WithTenant(t.Context(), "wechat-tenant")
			claimed := authorizedMemoryWechatChallenge(t, store, false)
			id, poll, now := pendingMemoryWechatAuthorization(t, store, false)
			store.AddUser(UserWithPassword{User: User{ID: "new-user", TenantID: "wechat-tenant", TenantCode: "demo", Username: "replacement", Status: "active"}})
			union, open := "union-1", "open-1"
			if alias == "open" {
				union = "new-union"
			} else {
				open = "new-open"
			}
			store.BindWechatIdentity("wx-app-id", "demo", union, open, "new-user")
			if u, err := store.FindUserByWechatIdentity(ctx, "demo", "wx-app-id", union, open); err != nil || u.ID != "new-user" {
				t.Fatalf("new binding missing: %v", err)
			}
			if c, err := store.ConsumeWechatLoginChallenge(ctx, id, poll, now); !errors.Is(err, ErrWechatIdentityUnbound) || c.UserID != "" {
				t.Fatalf("old claim survived single alias change: %v", err)
			}
			input := CreateSessionInput{TenantID: claimed.TenantID, UserID: claimed.UserID, TokenHash: HashToken(uuid.NewString()), AuthMethod: "wechat",
				SecurityEpoch: claimed.authorizedEpoch, wechatBinding: claimed.authorizedBinding, wechatPasswordHash: store.users["demo|teacher"].PasswordHash, ExpiresAt: now.Add(time.Hour)}
			if _, err := store.CreateSession(ctx, input); !errors.Is(err, ErrInvalidCredentials) || len(store.sessions) != 0 {
				t.Fatalf("rebound credential created session: %v", err)
			}
		})
	}
}

func TestWechatSessionRejectsStaleConsumedChallenge(t *testing.T) {
	for _, reason := range []string{"rebound", "password-reset", "unversioned", "wrong-tenant"} {
		t.Run(reason, func(t *testing.T) {
			_, store := wechatTestHandler(t)
			c := authorizedMemoryWechatChallenge(t, store, false)
			ctx := db.WithTenant(t.Context(), c.TenantID)
			input := CreateSessionInput{TenantID: c.TenantID, UserID: c.UserID, TokenHash: HashToken(uuid.NewString()), AuthMethod: "wechat",
				SecurityEpoch: c.authorizedEpoch, wechatBinding: c.authorizedBinding, wechatPasswordHash: store.users["demo|teacher"].PasswordHash, ExpiresAt: time.Now().Add(time.Hour)}
			switch reason {
			case "rebound":
				store.BindWechatIdentity("wx-app-id", "demo", "union-1", "open-1", c.UserID)
			case "password-reset":
				user, err := store.FindUserByID(ctx, c.TenantID, c.UserID)
				if err != nil {
					t.Fatal(err)
				}
				user.SecurityEpoch++
				store.AddUser(user)
			case "unversioned":
				input.wechatBinding = ""
			case "wrong-tenant":
				ctx = db.WithTenant(t.Context(), "foreign")
			}
			if got, err := store.CreateSession(ctx, input); !errors.Is(err, ErrInvalidCredentials) || got.ID != "" || len(store.sessions) != 0 {
				t.Fatalf("expected revoked challenge to create no session, got %s %v", got.ID, err)
			}
		})
	}
}

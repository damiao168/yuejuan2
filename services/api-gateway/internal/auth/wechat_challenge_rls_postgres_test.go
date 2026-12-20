package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

// 配合 TestPostgresWechatIdentityTenantRLS 的完整 HTTP 回调，单独检查数据库入口。
// 两校共用微信标识，错误的作用域、凭据和账号组合不能消耗正确挑战。
func TestPostgresWechatChallengeTenantRLS(t *testing.T) {
	owner, runtime := wechatChallengeDatabase(t, false)
	store := NewPostgresStore(runtime)
	ctx := t.Context()
	a := seedWechatLoginFixture(t, owner, "challenge-a")
	b := seedWechatLoginFixture(t, owner, "challenge-b")
	own, other, platform := db.WithTenant(ctx, a.tenant), db.WithTenant(ctx, b.tenant), db.WithTenant(ctx, PlatformTenantID)
	now := time.Now().UTC()
	mint := func() CreateWechatLoginChallengeInput {
		return CreateWechatLoginChallengeInput{
			ID: uuid.NewString(), StateHash: HashToken(uuid.NewString()), PollTokenHash: HashToken(uuid.NewString()),
			TenantCode: a.schoolCode, PublicDevice: true, ExpiresAt: now.Add(5 * time.Minute),
		}
	}
	first, second := mint(), mint()
	for _, input := range []CreateWechatLoginChallengeInput{first, second} {
		if err := store.CreateWechatLoginChallenge(ctx, input); err != nil {
			t.Fatal(err)
		}
	}
	invalid := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("expected invalid challenge, got %v", err)
		}
	}
	// 不能只靠 SQL 自己的 WHERE 隐藏表权限。角色在各作用域下都不能直读哈希或任意写状态。
	for _, scoped := range []context.Context{ctx, own, other, platform} {
		for _, query := range []string{
			"SELECT state_hash,poll_token_hash FROM public.auth_wechat_login_challenge",
			"INSERT INTO public.auth_wechat_login_challenge DEFAULT VALUES",
			"UPDATE public.auth_wechat_login_challenge SET status='authorized'",
			"DELETE FROM public.auth_wechat_login_challenge",
		} {
			_, err := runtime.ExecContext(scoped, query)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
				t.Fatalf("expected insufficient privilege for %q: %v", query, err)
			}
		}
	}
	for _, scoped := range []context.Context{own, other, platform} {
		invalid(store.CreateWechatLoginChallenge(scoped, mint()))
		_, err := store.FindWechatLoginChallengeByState(scoped, first.StateHash, now)
		invalid(err)
		_, err = store.FindWechatLoginChallenge(scoped, first.ID, first.PollTokenHash, now)
		invalid(err)
		invalid(store.FailWechatLoginChallenge(scoped, first.ID, first.StateHash, "wechat_authorization_failed", now))
	}
	pending, err := store.FindWechatLoginChallengeByState(ctx, first.StateHash, now)
	if err != nil || pending.ID != first.ID || pending.TenantCode != a.schoolCode || pending.Status != "pending" ||
		pending.StateHash != "" || pending.PollTokenHash != "" || pending.UserID != "" {
		t.Fatalf("wrong pending challenge projection: %v", err)
	}
	_, err = store.FindWechatLoginChallengeByState(ctx, first.PollTokenHash, now)
	invalid(err)
	_, err = store.FindWechatLoginChallenge(ctx, first.ID, second.PollTokenHash, now)
	invalid(err)
	invalid(store.FailWechatLoginChallenge(ctx, first.ID, second.StateHash, "wechat_authorization_failed", now))
	invalid(store.FailWechatLoginChallenge(ctx, first.ID, first.StateHash, "untrusted_error", now))

	auth := AuthorizeWechatLoginChallengeInput{
		ID: first.ID, StateHash: first.StateHash, TenantID: a.tenant, UserID: a.account,
		AppID: "wx-app", OpenID: "open-shared", UnionID: "union-shared",
	}
	for _, scoped := range []context.Context{ctx, other, platform} {
		invalid(store.AuthorizeWechatLoginChallenge(scoped, auth, now))
	}
	wrong := auth
	wrong.StateHash = second.StateHash
	invalid(store.AuthorizeWechatLoginChallenge(own, wrong, now))
	wrong = auth
	wrong.TenantID, wrong.UserID = b.tenant, b.account
	invalid(store.AuthorizeWechatLoginChallenge(other, wrong, now))
	wrong = auth
	wrong.AppID = "wrong-app"
	invalid(store.AuthorizeWechatLoginChallenge(own, wrong, now))

	// 在首次解析和授权之间引入跨校同码，写入时还要独立复核组织归属。
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.school(tenant_id,name,code,status)
VALUES ($1,'Synthetic duplicate',$2,'active')`, b.tenant, a.schoolCode)
	invalid(store.AuthorizeWechatLoginChallenge(own, auth, now))
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.school SET deleted_at=now() WHERE tenant_id=$1 AND code=$2`, b.tenant, a.schoolCode)
	if err := store.AuthorizeWechatLoginChallenge(own, auth, now); err != nil {
		t.Fatal(err)
	}
	invalid(store.AuthorizeWechatLoginChallenge(own, auth, now))
	invalid(store.FailWechatLoginChallenge(ctx, first.ID, first.StateHash, "wechat_account_unbound", now))
	_, err = store.FindWechatLoginChallengeByState(ctx, first.StateHash, now)
	invalid(err)
	for _, scoped := range []context.Context{other, platform} {
		_, err := store.FindWechatLoginChallenge(scoped, first.ID, first.PollTokenHash, now)
		invalid(err)
		_, err = store.ConsumeWechatLoginChallenge(scoped, first.ID, first.PollTokenHash, now)
		invalid(err)
	}
	_, err = store.ConsumeWechatLoginChallenge(ctx, first.ID, first.PollTokenHash, now)
	invalid(err)
	_, err = store.ConsumeWechatLoginChallenge(own, first.ID, first.StateHash, now)
	invalid(err)
	authorized, err := store.FindWechatLoginChallenge(ctx, first.ID, first.PollTokenHash, now)
	if err != nil || authorized.Status != "authorized" || authorized.UserID != a.account || authorized.TenantID != a.tenant ||
		authorized.StateHash != "" || authorized.PollTokenHash != "" {
		t.Fatalf("wrong authorized challenge projection: %v", err)
	}

	// 放宽连接池上限，让两个消费者可以同时更新同一行。
	runtime.SetMaxOpenConns(2)
	type outcome struct {
		challenge WechatLoginChallenge
		err       error
	}
	results := make(chan outcome, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			c, err := store.ConsumeWechatLoginChallenge(own, first.ID, first.PollTokenHash, now)
			results <- outcome{c, err}
		}()
	}
	close(start)
	successes := 0
	for range 2 {
		result := <-results
		if result.err != nil {
			invalid(result.err)
			continue
		}
		successes++
		c := result.challenge
		if c.Status != "consumed" || c.TenantID != a.tenant || c.UserID != a.account || !c.PublicDevice ||
			c.RememberDevice || c.ConsumedAt.IsZero() || c.StateHash != "" || c.PollTokenHash != "" {
			t.Fatal("unexpected consumption projection")
		}
	}
	if successes != 1 {
		t.Fatalf("successful consumptions=%d, want one", successes)
	}
	replay, err := store.FindWechatLoginChallenge(ctx, first.ID, first.PollTokenHash, now)
	if err != nil || replay.Status != "consumed" || replay.UserID != "" || replay.TenantID != "" {
		t.Fatalf("unexpected replay projection: %v", err)
	}

	// 用旧应用时间模拟外部换码跨过有效期。数据库不能让过期的状态回到授权或失败。
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.auth_wechat_login_challenge SET expires_at=now()-interval '1 second' WHERE id=$1`, second.ID)
	stale := now.Add(-time.Minute)
	auth.ID, auth.StateHash = second.ID, second.StateHash
	invalid(store.AuthorizeWechatLoginChallenge(own, auth, stale))
	invalid(store.FailWechatLoginChallenge(ctx, second.ID, second.StateHash, "wechat_account_unbound", stale))
	_, err = store.FindWechatLoginChallengeByState(ctx, second.StateHash, stale)
	invalid(err)
	expired, err := store.FindWechatLoginChallenge(ctx, second.ID, second.PollTokenHash, time.Now())
	if err != nil || expired.Status != "expired" {
		t.Fatalf("expired pending challenge lost: %v", err)
	}
}

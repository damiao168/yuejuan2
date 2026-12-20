package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
)

type wechatLoginFixture struct {
	tenant, code, school, schoolCode, account string
}

func seedWechatLoginFixture(t *testing.T, owner *sql.DB, code string) wechatLoginFixture {
	t.Helper()
	f := wechatLoginFixture{
		tenant: uuid.NewString(), code: code, school: uuid.NewString(), schoolCode: code + "-school", account: uuid.NewString(),
	}
	ctx := t.Context()
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.tenant(id,tenant_id,name,code,status)
VALUES($1,$1,'Synthetic WeChat tenant',$2,'active')`, f.tenant, f.code)
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.school(id,tenant_id,name,code,status)
VALUES($1,$2,'Synthetic WeChat school',$3,'active')`, f.school, f.tenant, f.schoolCode)
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.app_user(id,tenant_id,school_id,username,display_name,password_hash,status,must_change_password)
VALUES($1,$2,$3,'wx-user','Synthetic WeChat account','unused','active',true)`, f.account, f.tenant, f.school)
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.wechat_identity(tenant_id,user_id,app_id,open_id,union_id)
VALUES($1,$2,'wx-app','open-shared','union-shared')`, f.tenant, f.account)
	return f
}

func TestPostgresWechatIdentityTenantRLS(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for WeChat login under tenant RLS")
	}
	// 复制表不带正式 RLS 策略。两个租户在独占的已迁移 public 中绑定相同的微信标识。
	cfg := migratedAuthPostgresConfig(t, dsn)
	owner := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = owner.Close() })
	a := seedWechatLoginFixture(t, owner, "wx-tenant-a")
	b := seedWechatLoginFixture(t, owner, "wx-tenant-b")
	ctx := t.Context()
	runtime := loginRLSRuntime(t, ctx, owner, dsn, cfg.Database, "public")
	store := NewPostgresStore(runtime)

	var isolated bool
	if err := runtime.QueryRowContext(ctx, `
SELECT current_user='edugrade_tenant_runtime' AND row_security_active('public.wechat_identity')
  AND NOT EXISTS (SELECT FROM pg_roles WHERE rolname IN (session_user,current_user) AND (rolsuper OR rolbypassrls))
  AND NOT pg_has_role(session_user,'pg_database_owner','MEMBER')`).Scan(&isolated); err != nil || !isolated {
		t.Fatalf("expected non-bypass application pool: isolated=%v err=%v", isolated, err)
	}
	// 不带租户条件直接读表，防止 SQL 自身的过滤掩盖策略失效或复用连接遗留的上一个租户。
	for _, scope := range []string{"", a.tenant, b.tenant, PlatformTenantID, a.tenant, ""} {
		var visible string
		if err := runtime.QueryRowContext(db.WithTenant(ctx, scope), `
SELECT COALESCE(string_agg(tenant_id::text,','),'') FROM public.wechat_identity WHERE app_id='wx-app'`).Scan(&visible); err != nil {
			t.Fatal(err)
		}
		want := scope
		if scope == PlatformTenantID {
			want = ""
		}
		if visible != want {
			t.Fatalf("scope %q saw %q, want %q", scope, visible, want)
		}
	}

	for _, f := range []wechatLoginFixture{a, b, a} {
		for _, code := range []string{f.code, f.schoolCode} {
			user, err := store.FindUserByWechatIdentity(ctx, code, "wx-app", "union-shared", "open-shared")
			if err != nil || user.ID != f.account || user.TenantID != f.tenant || !user.MustChangePassword {
				t.Fatalf("login via %q returned wrong identity or initial password flag: user=%q err=%v", code, user.ID, err)
			}
		}
	}
	for _, ids := range [][2]string{{"", "open-shared"}, {"union-shared", ""}} {
		user, err := store.FindUserByWechatIdentity(db.WithTenant(ctx, a.tenant), a.schoolCode, "wx-app", ids[0], ids[1])
		if err != nil || user.ID != a.account {
			t.Fatalf("single WeChat identifier failed in matching scope: user=%q err=%v", user.ID, err)
		}
	}
	reject := func(ctx context.Context, code, app, union, open string) {
		t.Helper()
		if user, err := store.FindUserByWechatIdentity(ctx, code, app, union, open); !errors.Is(err, ErrWechatIdentityUnbound) || user.ID != "" {
			t.Fatalf("expected unbound result for code %q: user=%q err=%v", code, user.ID, err)
		}
	}
	reject(db.WithTenant(ctx, b.tenant), a.schoolCode, "wx-app", "union-shared", "open-shared")
	reject(ctx, "unknown", "wx-app", "union-shared", "open-shared")
	reject(ctx, a.code, "other-app", "union-shared", "open-shared")
	reject(ctx, a.code, "wx-app", "", "")
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.school(tenant_id,name,code,status)
VALUES($1,'Synthetic sibling','wx-sibling','active')`, a.tenant)
	reject(ctx, "wx-sibling", "wx-app", "union-shared", "open-shared")

	second := uuid.NewString()
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.app_user(id,tenant_id,school_id,username,display_name,password_hash,status)
VALUES($1,$2,$3,'wx-second','Synthetic second user','unused','active')`, second, a.tenant, a.school)
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.wechat_identity(tenant_id,user_id,app_id,open_id,union_id,deleted_at)
VALUES($1,$2,'wx-app','open-second','union-second',NULL),($1,$2,'wx-app','old-open','old-union',now())`, a.tenant, second)
	reject(ctx, a.schoolCode, "wx-app", "union-second", "open-shared")
	reject(ctx, a.schoolCode, "wx-app", "old-union", "old-open")

	handler := NewHandler(store, time.Hour, HandlerOptions{WechatEnabled: true, WechatAppID: "wx-app"})
	handler.wechatHTTPClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Query().Get("appid") != "wx-app" {
			t.Fatal("unexpected app used for synthetic WeChat exchange")
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(`{"openid":"open-shared","unionid":"union-shared"}`))}, nil
	})}
	verifyWechatLoginSession(t, handler, store, owner, a, b)
	reject(ctx, b.code, "wx-app", "union-shared", "open-shared")

	// 同一码在另一租户只指向空学校，微信账号仍然唯一。必须在查询绑定前就拒绝歧义。
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.school(tenant_id,name,code,status)
VALUES($1,'Synthetic duplicate school',$2,'active')`, b.tenant, a.schoolCode)
	reject(ctx, a.schoolCode, "wx-app", "union-shared", "open-shared")
	reject(db.WithTenant(ctx, a.tenant), a.schoolCode, "wx-app", "union-shared", "open-shared")
	if _, err := store.FindUserByLogin(ctx, a.schoolCode, "wx-user"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("ambiguous school code changed password-login result: %v", err)
	}
	challenge, _ := runWechatIdentityCallback(t, handler, store, a.schoolCode, http.StatusForbidden)
	if challenge.Status != "failed" || challenge.ErrorCode != "wechat_account_unbound" || challenge.UserID != "" {
		t.Fatalf("ambiguous callback should fail without disclosing an account: %q %q", challenge.Status, challenge.ErrorCode)
	}
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.school SET deleted_at=now() WHERE tenant_id=$1 AND code=$2`, b.tenant, a.schoolCode)
	if user, err := store.FindUserByWechatIdentity(ctx, a.schoolCode, "wx-app", "", "open-shared"); err != nil || user.ID != a.account {
		t.Fatalf("deleted duplicate school must not block the active school: user=%q err=%v", user.ID, err)
	}
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.school SET status='disabled' WHERE id=$1`, a.school)
	reject(ctx, a.schoolCode, "wx-app", "union-shared", "open-shared")
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.school SET code='platform',status='active' WHERE id=$1`, a.school)
	reject(ctx, "platform", "wx-app", "union-shared", "open-shared")
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.tenant SET status='disabled' WHERE id=$1`, a.tenant)
	reject(ctx, a.code, "wx-app", "union-shared", "open-shared")
}

func runWechatIdentityCallback(t *testing.T, h *Handler, store *PostgresStore, code string, want int) (WechatLoginChallenge, string) {
	t.Helper()
	// 只替换外部换码请求。state 和轮询凭据分别保存哈希，回调不接受额外的租户参数。
	state, token, id := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if err := store.CreateWechatLoginChallenge(t.Context(), CreateWechatLoginChallengeInput{
		ID: id, StateHash: HashToken(state), PollTokenHash: HashToken(token), TenantCode: code, ExpiresAt: time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	callback := httptest.NewRequest(http.MethodGet, "/api/v1/auth/wechat/callback?code=test-code&tenant_code=platform&state="+state, nil)
	out := httptest.NewRecorder()
	h.WechatCallback(out, callback)
	if out.Code != want {
		t.Fatalf("WeChat callback returned %d, want %d", out.Code, want)
	}
	challenge, err := store.FindWechatLoginChallenge(t.Context(), id, HashToken(token), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return challenge, `{"challenge_id":"` + id + `","poll_token":"` + token + `"}`
}

func verifyWechatLoginSession(t *testing.T, h *Handler, store *PostgresStore, owner *sql.DB, a, b wechatLoginFixture) {
	t.Helper()
	challenge, body := runWechatIdentityCallback(t, h, store, a.schoolCode, http.StatusOK)
	if challenge.Status != "authorized" || challenge.TenantID != a.tenant || challenge.UserID != a.account {
		t.Fatal("callback authorized the wrong identity")
	}
	poll := func(ctx context.Context, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/auth/wechat/session", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		h.PollWechatLogin(out, r)
		if out.Code != want {
			t.Fatalf("poll returned %d, want %d", out.Code, want)
		}
		return out
	}
	ctx := t.Context()
	poll(db.WithTenant(ctx, b.tenant), body, http.StatusUnauthorized)
	success := poll(ctx, body, http.StatusOK)
	var result struct {
		Status string `json:"status"`
		User   User   `json:"user"`
	}
	if err := json.Unmarshal(success.Body.Bytes(), &result); err != nil || result.Status != "authenticated" ||
		result.User.ID != a.account || result.User.TenantID != a.tenant || !result.User.MustChangePassword {
		t.Fatalf("wrong WeChat account or password-change requirement after polling: %v", err)
	}
	var session string
	for _, cookie := range success.Result().Cookies() {
		if cookie.Name == DefaultSessionCookieName && cookie.HttpOnly {
			session = cookie.Value
		}
	}
	account, err := store.FindUserBySession(ctx, HashToken(session), time.Now())
	if session == "" || err != nil || account.ID != a.account || account.TenantID != a.tenant {
		t.Fatalf("WeChat session belongs to the wrong identity: user=%q err=%v", account.ID, err)
	}
	replay := poll(ctx, body, http.StatusOK)
	if !strings.Contains(replay.Body.String(), `"status":"consumed"`) || len(replay.Result().Cookies()) != 0 {
		t.Fatal("replay must not create another WeChat session")
	}

	// 授权与轮询之间停用另一租户的账号。轮询必须再次检查账号，不能沿用回调时的状态。
	_, disabled := runWechatIdentityCallback(t, h, store, b.schoolCode, http.StatusOK)
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.app_user SET status='disabled' WHERE id=$1`, b.account)
	poll(ctx, disabled, http.StatusUnauthorized)
	var sessions int
	if err := owner.QueryRowContext(ctx, `SELECT count(*) FROM public.auth_session WHERE user_id IN ($1,$2) AND auth_method='wechat'`,
		a.account, b.account).Scan(&sessions); err != nil || sessions != 1 {
		t.Fatalf("expected one persisted WeChat session, got %d: %v", sessions, err)
	}
	t.Run("device-reuse", func(t *testing.T) {
		verifyWechatObservedDevice(t, h, store, owner, a, success)
	})
}

// 同一浏览器再次扫码应认出上次的设备，但不能把扫码观察升级为可信设备或多因素登录。
func verifyWechatObservedDevice(t *testing.T, h *Handler, store *PostgresStore, owner *sql.DB, f wechatLoginFixture, first *httptest.ResponseRecorder) {
	t.Helper()
	var device *http.Cookie
	for _, c := range first.Result().Cookies() {
		if c.Name == h.deviceCookieName {
			device = c
		}
	}
	if device == nil || device.Value == "" || !device.HttpOnly {
		t.Fatal("a persisted device must receive a private device cookie")
	}
	_, body := runWechatIdentityCallback(t, h, store, f.schoolCode, http.StatusOK)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/auth/wechat/session", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(device)
	second := httptest.NewRecorder()
	h.PollWechatLogin(second, req)
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), `"status":"authenticated"`) {
		t.Fatalf("second scan was not authenticated: status=%d", second.Code)
	}
	for _, c := range second.Result().Cookies() {
		if c.Name == h.deviceCookieName {
			t.Fatal("known device unexpectedly replaced its token")
		}
	}
	var devices, observed, sessions, recognized, failures int
	err := owner.QueryRowContext(t.Context(), `
SELECT count(*), count(*) FILTER (WHERE d.token_hash=$3 AND d.assurance_level=1
          AND d.trust_basis='wechat_observed' AND d.trusted_at IS NULL AND d.revoked_at IS NULL),
       (SELECT count(*) FROM auth_session s WHERE s.tenant_id=$1 AND s.user_id=$2 AND s.auth_method='wechat' AND s.auth_level=1),
       (SELECT count(*) FROM auth_risk_event e WHERE e.tenant_id=$1 AND e.user_id=$2 AND e.device_recognized AND NOT e.device_trusted),
       (SELECT count(*) FROM audit_log a WHERE a.tenant_id=$1 AND a.actor_id=$2 AND a.action IN
          ('auth.device_binding_persist_failed','auth.risk_event_persist_failed','auth.risk_evaluation_degraded'))
FROM auth_trusted_device d WHERE d.tenant_id=$1 AND d.user_id=$2`, f.tenant, f.account, HashToken(device.Value)).
		Scan(&devices, &observed, &sessions, &recognized, &failures)
	if err != nil || devices != 1 || observed != 1 || sessions != 2 || recognized != 1 || failures != 0 {
		t.Fatalf("devices=%d observed=%d sessions=%d recognized=%d persistence failures=%d err=%v", devices, observed, sessions, recognized, failures, err)
	}
}

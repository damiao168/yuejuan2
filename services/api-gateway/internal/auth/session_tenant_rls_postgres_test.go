package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/redis/go-redis/v9"
)

func sessionTenantRLSFixture(t *testing.T) (owner, runtime, maintenance *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL"))
	}
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL or YUEJUAN_BINDING_TEST_DATABASE_URL is required for session RLS")
	}
	cfg := migratedAuthPostgresConfig(t, dsn)
	owner = stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = owner.Close() })
	runtime = loginRLSRuntime(t, t.Context(), owner, dsn, cfg.Database, "public")
	maintenance = loginRLSPool(t, t.Context(), owner, dsn, cfg.Database, "public", true)
	return owner, runtime, maintenance
}

func TestPostgresSessionTenantRLS(t *testing.T) {
	ctx := t.Context()
	owner, runtime, maintenance := sessionTenantRLSFixture(t)
	store := NewPostgresStore(runtime)
	now := time.Now().UTC().Truncate(time.Microsecond)
	tenant, actor, foreign, peer := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, pair := range [][2]string{{tenant, actor}, {foreign, peer}} {
		execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.tenant(id,tenant_id,name,code,status)
VALUES($1,$1,'Synthetic session tenant',$1::uuid::text,'active')`, pair[0])
		execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.school(id,tenant_id,name,code,status)
VALUES(gen_random_uuid(),$1,'Synthetic school',$1::uuid::text,'active')`, pair[0])
		execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.app_user(id,tenant_id,username,display_name,password_hash,status,must_change_password)
VALUES($1,$2,'teacher','Synthetic teacher','unused','active',false)`, pair[1], pair[0])
	}
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.role(tenant_id,code,name,scope_type)
VALUES($1,'teacher','Teacher','exam_task')`, tenant)
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.user_role(tenant_id,user_id,role_id,data_scope)
SELECT tenant_id,$2,id,'{"scope":"exam_task"}' FROM public.role WHERE tenant_id=$1 AND code='teacher'`, tenant, actor)

	create := func(tenantID, userID, raw string) DeviceSession {
		t.Helper()
		// 登录服务已经验证账号，但还没有 WithUser。创建会话须在写入前绑定这个账号的租户。
		session, err := store.CreateSession(ctx, CreateSessionInput{
			TenantID: tenantID, UserID: userID, SecurityEpoch: 1, TokenHash: HashToken(raw),
			DeviceID: uuid.NewString(), SessionType: SessionTypePublicDevice, ExpiresAt: now.Add(time.Hour),
		})
		if err != nil || session.ID == "" {
			t.Fatalf("create session for verified account: %v", err)
		}
		return session
	}
	raw, otherRaw := uuid.NewString(), uuid.NewString()
	hash, otherHash := HashToken(raw), HashToken(otherRaw)
	current := create(tenant, actor, raw)
	other := create(foreign, peer, otherRaw)
	ownContext, foreignContext := db.WithTenant(ctx, tenant), db.WithTenant(ctx, foreign)
	t.Run("bound-identity", func(t *testing.T) {
		checkLoginTenantBoundary(t, store, tenant, actor, foreign)
	})
	maintenanceContext := db.WithTenantMaintenance(ctx)

	// 复用同一条运行连接，直接读取表来排除业务 WHERE 恰好掩盖串租户的情况。
	var pid int
	for _, scope := range []string{"", tenant, foreign, "", tenant, ""} {
		var backend int
		var visible string
		var restricted bool
		err := runtime.QueryRowContext(db.WithTenant(ctx, scope), `
SELECT pg_backend_pid(), coalesce(string_agg(tenant_id::text,','),''),
       current_user='edugrade_tenant_runtime' AND row_security_active('public.auth_session')
         AND NOT pg_has_role(session_user,'pg_database_owner','MEMBER')
FROM public.auth_session WHERE id IN ($1,$2)`, current.ID, other.ID).Scan(&backend, &visible, &restricted)
		if err != nil || !restricted || visible != scope || (pid != 0 && backend != pid) {
			t.Fatalf("runtime scope=%q saw %q restricted=%v backend=%d want=%d: %v", scope, visible, restricted, backend, pid, err)
		}
		pid = backend
	}
	var count int
	if err := owner.QueryRowContext(ctx, `SELECT active_session_count FROM public.platform_school_metrics WHERE tenant_id=$1`, tenant).Scan(&count); err != nil || count != 1 {
		t.Fatalf("active session count after login=%d: %v", count, err)
	}
	if err := maintenance.QueryRowContext(maintenanceContext, `SELECT count(*) FROM public.auth_session WHERE id IN ($1,$2)`, current.ID, other.ID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("maintenance session count=%d: %v", count, err)
	}
	if err := maintenance.QueryRowContext(ctx, `SELECT count(*) FROM public.auth_session`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("leaked maintenance session count=%d: %v", count, err)
	}
	if err := runtime.QueryRowContext(maintenanceContext, `SELECT count(*) FROM public.auth_session`).Scan(&count); err == nil {
		t.Fatal("ordinary pool accepted maintenance")
	}

	// 仅替代 Redis 的传输。签名、会话、授权变更日志及缓存命中判定均使用实际实现。
	var outcomes []string
	envelopes := map[string]string{}
	cache := NewRedisSessionGrantCache(sessionGrantCacheRedisStub{
		lookup: func(_ context.Context, key string, _, _ int64) *redis.StringCmd {
			return redis.NewStringResult(envelopes[key], nil)
		},
		store: func(_ context.Context, key string, value any, _ time.Duration) *redis.StatusCmd {
			envelopes[key] = value.(string)
			return redis.NewStatusResult("OK", nil)
		},
	}, strings.Repeat("s", 32), func(outcome string) { outcomes = append(outcomes, outcome) })
	cached := NewPostgresStore(runtime).WithSessionGrantCache(cache)
	read := func(scope context.Context, outcome string, roles ...string) {
		t.Helper()
		outcomes = nil
		user, err := cached.FindUserBySession(scope, hash, now)
		if err != nil || user.TenantID != tenant || user.ID != actor || !slices.Equal(user.Roles, roles) ||
			!slices.Equal(outcomes, []string{outcome}) {
			t.Fatalf("cached read id=%q roles=%v outcomes=%v, want %v and %q: %v", user.ID, user.Roles, outcomes, roles, outcome, err)
		}
	}
	deny := func(s *PostgresStore, scope context.Context, tokenHash string, allowLocked bool) {
		t.Helper()
		lookup := s.FindUserBySession
		if allowLocked {
			lookup = s.FindUserBySessionForReauthentication
		}
		user, err := lookup(scope, tokenHash, now)
		if !errors.Is(err, ErrUnauthenticated) || user.ID != "" || user.TenantID != "" {
			t.Fatalf("invalid session returned user=%q tenant=%q error=%v", user.ID, user.TenantID, err)
		}
	}
	read(ctx, "miss", "teacher")
	// 命中缓存时仍要按实时活跃时间判断写回。错过写入的匿名 UPDATE 会静默影响零行。
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.auth_session SET last_seen_at=$1 WHERE id IN ($2,$3)`, now.Add(-time.Hour), current.ID, other.ID)
	read(ctx, "hit", "teacher")
	var touched, untouched time.Time
	if err := owner.QueryRowContext(ctx, `
SELECT a.last_seen_at,b.last_seen_at FROM public.auth_session a, public.auth_session b WHERE a.id=$1 AND b.id=$2`,
		current.ID, other.ID).Scan(&touched, &untouched); err != nil || !touched.Equal(now) || !untouched.Equal(now.Add(-time.Hour)) {
		t.Fatalf("activity update own=%v other=%v: %v", touched, untouched, err)
	}
	for _, s := range []*PostgresStore{store, cached} {
		deny(s, foreignContext, hash, false)
		deny(s, foreignContext, hash, true)
		deny(s, ctx, hash[:63], false)
	}
	// 本地直连没有连接器，数据库看不到 Go 上下文的租户，也不能替换已绑定身份。
	local := NewPostgresStore(owner)
	if user, err := local.FindUserBySession(ctx, hash, now); err != nil || user.ID != actor {
		t.Fatalf("local session lookup: user=%q err=%v", user.ID, err)
	}
	deny(local, foreignContext, hash, true)
	deny(NewPostgresStore(maintenance), maintenanceContext, hash, true)
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.user_role SET deleted_at=now() WHERE tenant_id=$1 AND user_id=$2`, tenant, actor)
	read(ownContext, "stale")
	read(ctx, "hit")

	for _, scope := range []context.Context{ctx, foreignContext} {
		if err := store.DeleteSession(scope, hash, "user_logout"); err != nil {
			t.Fatal(err)
		}
		if ok, err := store.RevokeSession(scope, tenant, actor, current.ID, "user_revoked_device"); err != nil || ok {
			t.Fatalf("session revoked outside its tenant: %t, %v", ok, err)
		}
	}
	read(ctx, "hit")
	if ok, err := store.LockSession(ownContext, tenant, actor, hash, now); err != nil || !ok {
		t.Fatalf("lock session: %t, %v", ok, err)
	}
	deny(cached, ctx, hash, false)
	if user, err := cached.FindUserBySessionForReauthentication(ctx, hash, now); err != nil || user.ID != actor {
		t.Fatalf("locked session cannot reauthenticate: user=%q err=%v", user.ID, err)
	}
	if ok, err := store.MarkSessionReauthenticated(ownContext, tenant, actor, hash, now, now); err != nil || !ok {
		t.Fatalf("reauthenticate session: %t, %v", ok, err)
	}
	read(ctx, "hit")
	if ok, err := store.LockSession(ownContext, tenant, actor, hash, now); err != nil || !ok {
		t.Fatalf("relock session: %t, %v", ok, err)
	}
	// 退出入口需要允许锁定会话，同时将身份绑定到后续撤销操作。仅检查 HTTP 200 会漏掉零行更新。
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/auth/logout", nil)
	request.AddCookie(&http.Cookie{Name: DefaultSessionCookieName, Value: raw})
	response := httptest.NewRecorder()
	handler := NewHandler(cached, time.Hour)
	ReauthenticationAuthMiddleware(cached)(http.HandlerFunc(handler.Logout)).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("locked logout returned %d", response.Code)
	}
	deny(cached, ctx, hash, true)
	if user, err := store.FindUserBySession(ctx, otherHash, now); err != nil || user.ID != peer {
		t.Fatalf("foreign session lost after logout: user=%q err=%v", user.ID, err)
	}
	if err := owner.QueryRowContext(ctx, `SELECT active_session_count FROM public.platform_school_metrics WHERE tenant_id=$1`, tenant).Scan(&count); err != nil || count != 0 {
		t.Fatalf("active session count after logout=%d: %v", count, err)
	}

	// 单设备撤销、全设备退出都应使已签名的旧投影立即失效。
	firstRaw, secondRaw := uuid.NewString(), uuid.NewString()
	first := create(tenant, actor, firstRaw)
	create(tenant, actor, secondRaw)
	for _, token := range []string{firstRaw, secondRaw} {
		if user, err := cached.FindUserBySession(ctx, HashToken(token), now); err != nil || user.ID != actor {
			t.Fatalf("warm session cache for revocation: %v", err)
		}
	}
	devices, err := store.ListSessions(ownContext, tenant, actor, HashToken(firstRaw), now)
	if err != nil || len(devices) != 2 {
		t.Fatalf("list devices count=%d: %v", len(devices), err)
	}
	if ok, err := store.RevokeSession(ownContext, tenant, actor, first.ID, "user_revoked_device"); err != nil || !ok {
		t.Fatalf("revoke one session: %t, %v", ok, err)
	}
	deny(cached, ctx, HashToken(firstRaw), true)
	if revoked, err := store.RevokeAllSessions(ownContext, tenant, actor, "user_logout_all"); err != nil || revoked != 1 {
		t.Fatalf("revoke remaining devices count=%d: %v", revoked, err)
	}
	deny(cached, ctx, HashToken(secondRaw), true)
}

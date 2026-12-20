package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

type credentialRLSFixture struct {
	tenant, user, peer, token, code string
	flow, status, reason, action    string
	invalid                         error
	expires                         time.Time
}

func seedCredentialRLS(t *testing.T, owner *sql.DB, flow, code string) credentialRLSFixture {
	t.Helper()
	ctx := t.Context()
	f := credentialRLSFixture{
		tenant: uuid.NewString(), user: uuid.NewString(), peer: uuid.NewString(), token: uuid.NewString(),
		flow: flow, code: code, expires: time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond),
		status: "invited", reason: "account_activated", action: "auth.account_activated", invalid: ErrActivationInvalid,
	}
	if flow == "recovery" {
		f.status, f.reason, f.action, f.invalid = "active", "credential_recovery", "auth.credential_recovery_completed", ErrRecoveryInvalid
	}
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.tenant(id,tenant_id,name,code,status)
VALUES($1,$1,'Synthetic credential tenant',$2,'active')`, f.tenant, f.code)
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.app_user(id,tenant_id,username,display_name,password_hash,status,must_change_password)
VALUES ($1,$2,'target','Synthetic target','old-hash',$3,true), ($4,$2,'peer','Synthetic peer','peer-hash','active',false)`,
		f.user, f.tenant, f.status, f.peer)
	if flow == "recovery" {
		execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.auth_recovery(tenant_id,user_id,token_hash,expires_at,created_by)
VALUES($1,$2,$3,$4,$5)`, f.tenant, f.user, HashToken(f.token), f.expires, f.peer)
	} else {
		execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.auth_activation(tenant_id,user_id,token_hash,expires_at)
VALUES($1,$2,$3,$4)`, f.tenant, f.user, HashToken(f.token), f.expires)
	}
	// 给同租户另一个账号保留有效会话和设备，防止撤销条件遗漏 user_id。
	for _, user := range []string{f.user, f.peer} {
		execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.auth_session(tenant_id,user_id,device_id,token_hash,expires_at)
VALUES($1,$2,'browser',$3,$4)`, f.tenant, user, HashToken(uuid.NewString()), f.expires)
		execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.auth_trusted_device(tenant_id,user_id,token_hash,expires_at)
VALUES($1,$2,$3,$4)`, f.tenant, user, HashToken(uuid.NewString()), f.expires)
	}
	return f
}

func (f credentialRLSFixture) preview(ctx context.Context, store *PostgresStore, now time.Time) (string, error) {
	if f.flow == "activation" {
		out, err := store.FindActivation(ctx, HashToken(f.token), now)
		return out.TenantCode, err
	}
	out, err := store.FindRecovery(ctx, HashToken(f.token), now)
	return out.TenantCode, err
}

// 匿名请求先从令牌找到租户，再查目标账号。漏绑租户会使管理员也回退到普通账号的口令要求。
func (f credentialRLSFixture) checkRoleMinimum(t *testing.T, owner *sql.DB, store *PostgresStore) {
	t.Helper()
	ctx := t.Context()
	role := uuid.NewString()
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.role(id, tenant_id, code, name, scope_type)
VALUES ($1, $2, 'tenant_admin', 'Synthetic administrator', 'tenant')`, role, f.tenant)
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.user_role(tenant_id, user_id, role_id, data_scope)
VALUES ($1, $2, $4, '{"scope":"tenant"}'), ($1, $3, $4, '{"scope":"tenant"}')`, f.tenant, f.user, f.peer, role)
	check := func(want int) {
		t.Helper()
		if f.flow == "activation" {
			out, err := store.FindActivation(ctx, HashToken(f.token), time.Now().UTC())
			if err != nil || out.PasswordMinLength != want {
				t.Fatalf("activation password minimum=%d want=%d err=%v", out.PasswordMinLength, want, err)
			}
			return
		}
		out, err := store.FindRecovery(ctx, HashToken(f.token), time.Now().UTC())
		if err != nil || out.PasswordMinLength != want {
			t.Fatalf("recovery password minimum=%d want=%d err=%v", out.PasswordMinLength, want, err)
		}
	}
	check(12)
	// 同校另一位管理员仍在职，不能把他的角色算到已撤权的目标账号上。
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.user_role SET deleted_at=now()
WHERE tenant_id=$1 AND user_id=$2 AND role_id=$3`, f.tenant, f.user, role)
	check(8)
}

type credentialAttempt struct {
	tenant, user string
	err          error
}

func (f credentialRLSFixture) consume(ctx context.Context, store *PostgresStore, now time.Time) credentialAttempt {
	if f.flow == "activation" {
		out, err := store.ActivateUser(ctx, HashToken(f.token), "test-hash", now)
		return credentialAttempt{out.TenantID, out.UserID, err}
	}
	out, err := store.CompleteRecovery(ctx, HashToken(f.token), "test-hash", now)
	return credentialAttempt{out.TenantID, out.UserID, err}
}

func (f credentialRLSFixture) reject(t *testing.T, ctx context.Context, store *PostgresStore, now time.Time) {
	t.Helper()
	if code, err := f.preview(ctx, store, now); !errors.Is(err, f.invalid) || code != "" {
		t.Fatalf("%s preview exposed tenant %q or returned wrong error: %v", f.flow, code, err)
	}
	if got := f.consume(ctx, store, now); !errors.Is(got.err, f.invalid) || got.user != "" || got.tenant != "" {
		t.Fatalf("%s accepted invalid credential or exposed an account: %+v", f.flow, got)
	}
}

// 读取独立管理连接上的已提交状态。HTTP 成功不能证明设备已撤销，也不能证明尽力写入的审计已落库。
func (f credentialRLSFixture) checkState(t *testing.T, owner *sql.DB, completed bool, requestID string) {
	t.Helper()
	var status, password, reason string
	var epoch int
	var mustChange, used, revoked, deviceRevoked, peerIntact bool
	err := owner.QueryRowContext(t.Context(), `
SELECT u.status,u.password_hash,u.security_epoch,u.must_change_password,c.used_at IS NOT NULL,
       s.revoked_at IS NOT NULL,COALESCE(s.revoke_reason,''),d.revoked_at IS NOT NULL,
       EXISTS (SELECT FROM public.auth_session ps JOIN public.auth_trusted_device pd USING (tenant_id,user_id)
               WHERE ps.tenant_id=u.tenant_id AND ps.user_id=$3 AND ps.revoked_at IS NULL AND pd.revoked_at IS NULL)
FROM public.app_user u
JOIN public.auth_`+f.flow+` c ON c.tenant_id=u.tenant_id AND c.user_id=u.id
JOIN public.auth_session s ON s.tenant_id=u.tenant_id AND s.user_id=u.id
JOIN public.auth_trusted_device d ON d.tenant_id=u.tenant_id AND d.user_id=u.id
WHERE u.tenant_id=$1 AND u.id=$2 AND c.token_hash=$4`, f.tenant, f.user, f.peer, HashToken(f.token)).
		Scan(&status, &password, &epoch, &mustChange, &used, &revoked, &reason, &deviceRevoked, &peerIntact)
	if err != nil {
		t.Fatal(err)
	}
	if used != completed || revoked != completed || deviceRevoked != (completed && f.flow == "recovery") || !peerIntact {
		t.Fatalf("%s completed=%v used=%v revoked=%v device revoked=%v peer intact=%v", f.flow, completed, used, revoked, deviceRevoked, peerIntact)
	}
	if completed {
		passwordOK := password == "test-hash"
		if requestID != "" {
			passwordOK = CheckPassword(password, "SyntheticCredential123!")
		}
		if !passwordOK || status != "active" || epoch != 2 || mustChange || reason != f.reason {
			t.Fatalf("%s failed to commit exactly one credential change and session revocation", f.flow)
		}
	} else if password != "old-hash" || status != f.status || epoch != 1 || !mustChange || reason != "" {
		t.Fatalf("%s rejection or rollback left a partial credential change", f.flow)
	}

	var strong, events, matching int
	err = owner.QueryRowContext(t.Context(), `
SELECT count(*) FILTER (WHERE action='strong.app_user.update' AND tenant_id=$1 AND after_value->>'security_epoch'='2'),
       count(*) FILTER (WHERE action=$3),
       count(*) FILTER (WHERE action=$3 AND tenant_id=$1 AND actor_id=$2 AND request_id=$4)
FROM public.audit_log WHERE target_id=$2`, f.tenant, f.user, f.action, requestID).Scan(&strong, &events, &matching)
	wantStrong, wantEvents := 0, 0
	if completed {
		wantStrong = 1
		if requestID != "" {
			wantEvents = 1
		}
	}
	if err != nil || strong != wantStrong || events != wantEvents || matching != wantEvents {
		t.Fatalf("%s audit counts strong=%d events=%d matching=%d: %v", f.flow, strong, events, matching, err)
	}
}

func (f credentialRLSFixture) checkRejections(t *testing.T, owner *sql.DB, store *PostgresStore, otherTenant string) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC()
	for _, scope := range []string{otherTenant, PlatformTenantID} {
		f.reject(t, db.WithTenant(ctx, scope), store, now)
	}
	// 单独放入已撤销的旧链接，账号此时仍可用，不能靠账号状态或版本变化拒绝重放。
	old := f
	old.token = uuid.NewString()
	if f.flow == "recovery" {
		execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.auth_recovery(tenant_id,user_id,token_hash,expires_at,created_by,used_at)
VALUES($1,$2,$3,$4,$5,now())`, f.tenant, f.user, HashToken(old.token), f.expires, f.peer)
	} else {
		execAuthScopeFixture(t, ctx, owner, `INSERT INTO public.auth_activation(tenant_id,user_id,token_hash,expires_at,used_at)
VALUES($1,$2,$3,$4,now())`, f.tenant, f.user, HashToken(old.token), f.expires)
	}
	old.reject(t, ctx, store, now)
	f.reject(t, ctx, store, f.expires)
	f.reject(t, ctx, store, f.expires.Add(time.Second))
	if code, err := f.preview(db.WithTenant(ctx, f.tenant), store, now); err != nil || code != f.code {
		t.Fatalf("matching preview tenant=%q err=%v", code, err)
	}
	// 预览后账号、租户或安全版本失效，真正在锁内消费时仍须拒绝。
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.tenant SET status='disabled' WHERE id=$1`, f.tenant)
	f.reject(t, ctx, store, now)
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.tenant SET status='active' WHERE id=$1`, f.tenant)
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.app_user SET status='disabled' WHERE id=$1`, f.user)
	f.reject(t, ctx, store, now)
	execAuthScopeFixture(t, ctx, owner, `UPDATE public.app_user SET status=$2 WHERE id=$1`, f.user, f.status)
	if f.flow == "recovery" {
		execAuthScopeFixture(t, ctx, owner, `UPDATE public.auth_recovery SET security_epoch=2 WHERE user_id=$1 AND used_at IS NULL`, f.user)
		f.reject(t, ctx, store, now)
		execAuthScopeFixture(t, ctx, owner, `UPDATE public.auth_recovery SET security_epoch=1 WHERE user_id=$1 AND used_at IS NULL`, f.user)
	}
}

func (f credentialRLSFixture) checkRollback(t *testing.T, owner *sql.DB, store *PostgresStore) {
	t.Helper()
	ctx := t.Context()
	// 让最后一次撤销在真实 PostgreSQL 里失败。移除故障后，同一令牌应能重新提交。
	lastTable := "public.auth_session"
	if f.flow == "recovery" {
		lastTable = "public.auth_trusted_device"
	}
	execAuthScopeFixture(t, ctx, owner, `ALTER TABLE `+lastTable+` ADD CONSTRAINT credential_test_revoke CHECK (revoked_at IS NULL) NOT VALID`)
	attempt := f.consume(ctx, store, time.Now().UTC())
	execAuthScopeFixture(t, ctx, owner, `ALTER TABLE `+lastTable+` DROP CONSTRAINT credential_test_revoke`)
	var pgErr *pgconn.PgError
	if !errors.As(attempt.err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "credential_test_revoke" || attempt.tenant != "" || attempt.user != "" {
		t.Fatalf("expected injected revocation failure, got %+v: %v", attempt, attempt.err)
	}
	f.checkState(t, owner, false, "")
}

func TestPostgresCredentialCompletionTenantRLS(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for credential completion under tenant RLS")
	}
	cfg := migratedAuthPostgresConfig(t, dsn)
	owner := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = owner.Close() })
	ctx := t.Context()
	a := seedCredentialRLS(t, owner, "activation", "activation-a")
	b := seedCredentialRLS(t, owner, "recovery", "recovery-b")
	runtime := loginRLSRuntime(t, ctx, owner, dsn, cfg.Database, "public")
	store := NewPostgresStore(runtime)
	handler := NewHandler(store, time.Hour)

	var pid int
	var isolated bool
	if err := runtime.QueryRowContext(ctx, `
SELECT pg_backend_pid(), current_user='edugrade_tenant_runtime' AND row_security_active('public.auth_trusted_device')
  AND row_security_active('public.user_role')
  AND NOT EXISTS (SELECT FROM pg_roles WHERE rolname IN (session_user,current_user) AND (rolsuper OR rolbypassrls))
  AND NOT pg_has_role(session_user,'pg_database_owner','MEMBER')`).Scan(&pid, &isolated); err != nil || !isolated {
		t.Fatalf("expected low-privilege credential pool: isolated=%v err=%v", isolated, err)
	}

	t.Run("role-minimum", func(t *testing.T) {
		a.checkRoleMinimum(t, owner, store)
		b.checkRoleMinimum(t, owner, store)
	})

	// 先单测恢复事务。审计约束若先拦下旧代码，就无法观察其在最后撤销设备时才切换租户的问题。
	t.Run("recovery-rollback", func(t *testing.T) {
		b.checkRollback(t, owner, store)
	})

	// 只在随机隔离库检查运行连接写审计时的实际租户。既覆盖账号触发器，也覆盖提交后的 HTTP 事件。
	execAuthScopeFixture(t, ctx, owner, `ALTER TABLE public.audit_log ADD CONSTRAINT credential_test_audit_scope
CHECK (current_user <> 'edugrade_tenant_runtime' OR tenant_id::text IS NOT DISTINCT FROM current_setting('edugrade.tenant_id',true)) NOT VALID`)
	for _, pair := range [][2]credentialRLSFixture{{b, a}, {a, b}} {
		f, other := pair[0], pair[1]
		t.Run(f.flow, func(t *testing.T) {
			f.checkRejections(t, owner, store, other.tenant)
			if f.flow == "activation" {
				f.checkRollback(t, owner, store)
			}

			requestID := uuid.NewString()
			for _, want := range []int{http.StatusOK, http.StatusBadRequest} {
				body := `{"token":"` + f.token + `","password":"SyntheticCredential123!"}`
				req := httptest.NewRequestWithContext(logger.WithRequestID(ctx, requestID), http.MethodPost, "/api/v1/auth/"+f.flow+"/complete", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Tenant-ID", other.tenant)
				out := httptest.NewRecorder()
				if f.flow == "activation" {
					handler.CompleteActivation(out, req)
				} else {
					handler.CompleteRecovery(out, req)
				}
				if out.Code != want || len(out.Header().Values("Set-Cookie")) != 0 {
					t.Fatalf("completion response %d, want %d and no automatic login", out.Code, want)
				}
			}
			f.reject(t, ctx, store, time.Now().UTC())
			f.checkState(t, owner, true, requestID)
			if f.flow == "recovery" {
				other.checkState(t, owner, false, "")
			}
		})
	}

	// 在同一后端连接上依次切换租户与匿名请求，不用 WHERE 条件替代真实设备表的行级隔离。
	for _, scope := range []string{a.tenant, b.tenant, "", a.tenant, ""} {
		var visible string
		var backend int
		if err := runtime.QueryRowContext(db.WithTenant(ctx, scope), `
SELECT pg_backend_pid(), COALESCE(string_agg(DISTINCT tenant_id::text,','),'') FROM public.auth_trusted_device`).Scan(&backend, &visible); err != nil || backend != pid || visible != scope {
			t.Fatalf("scope=%q saw %q pid=%d want %d: %v", scope, visible, backend, pid, err)
		}
	}

	// 单个池最多一条连接，另建一个同权限池，让两个事务有机会同时争用同一令牌。
	second := NewPostgresStore(loginRLSRuntime(t, ctx, owner, dsn, cfg.Database, "public"))
	for _, flow := range []string{"activation", "recovery"} {
		t.Run(flow+"-concurrent", func(t *testing.T) {
			f := seedCredentialRLS(t, owner, flow, "concurrent-"+flow)
			start := make(chan struct{})
			results := make(chan credentialAttempt, 2)
			for _, s := range []*PostgresStore{store, second} {
				go func() {
					<-start
					results <- f.consume(ctx, s, time.Now().UTC())
				}()
			}
			close(start)
			success, replay := <-results, <-results
			if success.err != nil {
				success, replay = replay, success
			}
			if success.err != nil || success.tenant != f.tenant || success.user != f.user || !errors.Is(replay.err, f.invalid) || replay.tenant != "" || replay.user != "" {
				t.Fatalf("expected one commit and one invalid token: %v, %v", success.err, replay.err)
			}
			f.checkState(t, owner, true, "")
		})
	}
}

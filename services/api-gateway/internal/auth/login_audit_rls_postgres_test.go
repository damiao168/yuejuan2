package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
)

// 入口检查允许通过，预占额度时失败。未知账号在这一分支也应留下平台审计。
type auditReservationBlocked struct{ alwaysBlockedLoginGuard }

func (auditReservationBlocked) Check(context.Context, LoginAttempt, time.Time) (LoginLimit, bool) {
	return LoginLimit{}, false
}
func (auditReservationBlocked) Reserve(context.Context, *LoginAttempt, time.Time) (LoginLimit, bool) {
	return LoginLimit{Bucket: "source", RetryAfter: time.Minute}, true
}
func (auditReservationBlocked) ReleaseReservation(context.Context, LoginAttempt) {}

type auditUnavailableRisk struct{ degradedRiskEvaluator }

func (auditUnavailableRisk) RecordLogin(context.Context, RiskEvent) error {
	return errors.New("risk event unavailable")
}
func (auditUnavailableRisk) ObserveDevice(context.Context, ObservedDeviceInput) error {
	return errors.New("device unavailable")
}

func TestLoginAuditTenantRLSPostgres(t *testing.T) {
	owner, runtime, _ := sessionTenantRLSFixture(t)
	ctx := t.Context()
	tenant, actor, other := uuid.NewString(), uuid.NewString(), uuid.NewString()
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO tenant(id,tenant_id,name,code,status) VALUES
($1,$1,'Synthetic login school','audit-login-school','active'),
($2,$2,'Other login school','audit-other-school','active')`, tenant, other)
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO app_user(id,tenant_id,username,display_name,password_hash,status,must_change_password)
VALUES($1,$2,'teacher','Synthetic teacher',crypt($3,gen_salt('bf')),'active',false)`, actor, tenant, loginServicePassword)
	var active bool
	if err := runtime.QueryRowContext(ctx, `SELECT row_security_active('public.audit_log') AND current_user='edugrade_tenant_runtime'`).Scan(&active); err != nil || !active {
		t.Fatalf("audit checks require an RLS-restricted connection: %v", err)
	}

	store := NewPostgresStore(runtime)
	for _, tc := range []struct {
		name, identifier, password string
		bound, auditTenant, actor  string
		guard                      LoginAttemptGuard
		failure                    LoginFailure
		action                     string
	}{
		{"wrong", "teacher", "incorrect", "", tenant, actor, nil, LoginFailureInvalidCredentials, "auth.login_failed"},
		{"missing", "nobody", "incorrect", "", PlatformTenantID, "", nil, LoginFailureInvalidCredentials, "auth.login_failed"},
		{"foreign", "teacher", loginServicePassword, other, other, "", nil, LoginFailureInvalidCredentials, "auth.login_failed"},
		{"blocked", "teacher", "incorrect", "", tenant, actor, alwaysBlockedLoginGuard{}, LoginFailureRateLimited, "auth.login_rate_limited"},
		{"reservation", "nobody", "incorrect", "", PlatformTenantID, "", auditReservationBlocked{}, LoginFailureRateLimited, "auth.login_rate_limited"},
		{"success", "teacher", loginServicePassword, "", tenant, actor, nil, "", "auth.login_succeeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guard := tc.guard
			if guard == nil {
				guard = NewMemoryLoginAttemptGuard(5, time.Hour)
			}
			service := NewLoginService(store, store, store, store, guard, auditUnavailableRisk{}, LoginServiceOptions{
				SessionTTL: time.Hour, DeviceBindingTTL: DefaultDeviceBindingTTL, RiskMode: "shadow",
			})
			cmd := validLoginCommand()
			cmd.TenantCode, cmd.Identifier, cmd.Password, cmd.RequestID = "audit-login-school", tc.identifier, tc.password, uuid.NewString()
			result, err := service.Login(db.WithTenant(ctx, tc.bound), cmd)
			actions := []string{tc.action}
			if tc.failure != "" {
				requireLoginFailure(t, err, tc.failure)
				if result.Token != "" {
					t.Fatal("failed login issued a session")
				}
			} else {
				if err != nil || result.Token == "" || result.User.ID != actor {
					t.Fatalf("verified login failed: %v", err)
				}
				actions = append(actions, "auth.risk_evaluation_degraded", "auth.risk_event_persist_failed", "auth.device_binding_persist_failed")
			}
			// 直接查已提交记录。仅检查服务返回值无法发现尽力写入的审计被策略拒绝。
			for _, action := range actions {
				var total, correct int
				err := owner.QueryRowContext(ctx, `
SELECT count(*), count(*) FILTER (WHERE tenant_id=$3 AND actor_id IS NOT DISTINCT FROM NULLIF($4,'')::uuid
 AND record_hash IS NOT NULL AND append_sequence IS NOT NULL)
FROM audit_log WHERE request_id=$1 AND action=$2`, cmd.RequestID, action, tc.auditTenant, tc.actor).Scan(&total, &correct)
				if err != nil || total != 1 || correct != 1 {
					t.Fatalf("%s audit total=%d correct=%d: %v", action, total, correct, err)
				}
			}
		})
	}
	var upgraded bool
	var sessions, changes int
	err := owner.QueryRowContext(ctx, `
SELECT password_hash LIKE '$argon2id$%',
 (SELECT count(*) FROM auth_session WHERE user_id=$1),
 (SELECT count(*) FROM audit_log WHERE tenant_id=$2 AND target_id=$1 AND action='strong.app_user.update')
FROM app_user WHERE id=$1 AND tenant_id=$2`, actor, tenant).Scan(&upgraded, &sessions, &changes)
	if err != nil || !upgraded || sessions != 1 || changes != 1 {
		t.Fatalf("credential upgrade=%v sessions=%d changes=%d: %v", upgraded, sessions, changes, err)
	}
}

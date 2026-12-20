package auth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

// 在处理器已读到用户、即将写入会话时触发撤销，避免测试依赖调度和睡眠。
type revokeBeforeWechatInsert struct {
	*PostgresStore
	revoke func()
}

func (s revokeBeforeWechatInsert) CreateSession(ctx context.Context, input CreateSessionInput) (DeviceSession, error) {
	s.revoke()
	return s.PostgresStore.CreateSession(ctx, input)
}

func TestPostgresWechatRevocationBeforeSession(t *testing.T) {
	owner, runtime := wechatChallengeDatabase(t, false)
	store := NewPostgresStore(runtime)
	h := NewHandler(store, time.Hour, HandlerOptions{WechatEnabled: true, WechatAppID: "wx-app"})
	h.wechatHTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"openid":"open-shared","unionid":"union-shared"}`))}, nil
	})}
	// 既覆盖扫码回调至轮询之间的撤销，也覆盖领取后、实际 INSERT 前的撤销。
	for _, reason := range []string{"password", "unbound", "restored", "replaced", "after-claim", "after-claim-password", "during-issue", "insert-failure", "normal", "local-owner"} {
		t.Run(reason, func(t *testing.T) {
			currentStore := store
			if reason == "local-owner" {
				owner.SetMaxOpenConns(1)
				currentStore = NewPostgresStore(owner)
			}
			a := seedWechatLoginFixture(t, owner, "wx-revoke-"+reason)
			ctx := t.Context()
			scoped := db.WithTenant(ctx, a.tenant)
			input := func() CreateSessionInput {
				now := time.Now().UTC()
				id, state, poll := uuid.NewString(), HashToken(uuid.NewString()), HashToken(uuid.NewString())
				if err := currentStore.CreateWechatLoginChallenge(ctx, CreateWechatLoginChallengeInput{ID: id, StateHash: state, PollTokenHash: poll, TenantCode: a.schoolCode, ExpiresAt: now.Add(time.Minute)}); err != nil {
					t.Fatal(err)
				}
				auth := AuthorizeWechatLoginChallengeInput{ID: id, StateHash: state, TenantID: a.tenant, UserID: a.account, AppID: "wx-app", OpenID: "open-shared", UnionID: "union-shared"}
				if err := currentStore.AuthorizeWechatLoginChallenge(scoped, auth, now); err != nil {
					t.Fatal(err)
				}
				c, err := currentStore.ConsumeWechatLoginChallenge(scoped, id, poll, now)
				if err != nil || c.authorizedEpoch <= 0 || c.authorizedBinding == "" {
					t.Fatalf("cannot claim valid challenge: %v", err)
				}
				return CreateSessionInput{TenantID: a.tenant, UserID: a.account, DeviceID: uuid.NewString(), TokenHash: HashToken(uuid.NewString()), SessionType: SessionTypeStandard, AuthMethod: "wechat",
					SecurityEpoch: c.authorizedEpoch, wechatBinding: c.authorizedBinding, wechatPasswordHash: "unused", ExpiresAt: now.Add(time.Hour)}
			}
			var credential CreateSessionInput
			var body string
			after := strings.HasPrefix(reason, "after-claim")
			direct := after || reason == "normal" || reason == "local-owner" || reason == "insert-failure"
			if direct {
				credential = input()
			} else {
				_, body = runWechatIdentityCallback(t, h, store, a.schoolCode, http.StatusOK)
			}
			switch reason {
			case "password", "after-claim-password":
				execAuthScopeFixture(t, ctx, owner, `UPDATE public.app_user SET security_epoch=security_epoch+1 WHERE id=$1`, a.account)
			case "unbound", "restored", "after-claim":
				execAuthScopeFixture(t, ctx, owner, `UPDATE public.wechat_identity SET deleted_at=now() WHERE user_id=$1`, a.account)
				if reason == "restored" || after {
					execAuthScopeFixture(t, ctx, owner, `UPDATE public.wechat_identity SET deleted_at=NULL WHERE user_id=$1`, a.account)
				}
			case "replaced":
				execAuthScopeFixture(t, ctx, owner, `UPDATE public.wechat_identity SET open_id='replacement', union_id=NULL WHERE user_id=$1`, a.account)
			}
			want := 0
			if reason == "insert-failure" {
				execAuthScopeFixture(t, ctx, owner, `ALTER TABLE public.auth_session ADD CONSTRAINT reject_issue_for_test CHECK (auth_method<>'wechat') NOT VALID`)
				defer execAuthScopeFixture(t, ctx, owner, `ALTER TABLE public.auth_session DROP CONSTRAINT reject_issue_for_test`)
				var pgErr *pgconn.PgError
				if session, err := currentStore.CreateSession(scoped, credential); !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "reject_issue_for_test" || session.ID != "" {
					t.Fatalf("expected injected session insert failure: %v", err)
				}
			} else if direct {
				got, err := currentStore.CreateSession(scoped, credential)
				if !after {
					if err != nil || got.ID == "" {
						t.Fatalf("valid credential: %v", err)
					}
					want = 1
				} else if !errors.Is(err, ErrInvalidCredentials) || got.ID != "" {
					t.Fatalf("revoked credential created session: %v", err)
				}
			} else {
				poller := h
				triggered := false
				if reason == "during-issue" {
					poller = NewHandler(revokeBeforeWechatInsert{store, func() {
						triggered = true
						execAuthScopeFixture(t, ctx, owner, `UPDATE public.wechat_identity SET deleted_at=now() WHERE user_id=$1`, a.account)
					}}, time.Hour, HandlerOptions{WechatEnabled: true, WechatAppID: "wx-app"})
				}
				for i, status := range []int{http.StatusUnauthorized, http.StatusOK} {
					req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/auth/wechat/session", strings.NewReader(body))
					req.Header.Set("Content-Type", "application/json")
					out := httptest.NewRecorder()
					poller.PollWechatLogin(out, req)
					if out.Code != status || len(out.Header().Values("Set-Cookie")) != 0 || (i == 1 && !strings.Contains(out.Body.String(), `"status":"consumed"`)) {
						t.Fatalf("revoked poll %d status=%d want=%d and no cookies", i, out.Code, status)
					}
				}
				if reason == "during-issue" && !triggered {
					t.Fatal("did not reach session insertion")
				}
			}
			if reason == "local-owner" {
				var scope string
				if err := owner.QueryRowContext(ctx, `SELECT coalesce(current_setting('edugrade.tenant_id',true),'')`).Scan(&scope); err != nil || scope != "" {
					t.Fatalf("local owner kept tenant after callback or poll: %q %v", scope, err)
				}
			}
			var touched bool
			if err := owner.QueryRowContext(ctx, `SELECT last_login_at IS NOT NULL FROM public.app_user WHERE id=$1`, a.account).Scan(&touched); err != nil || touched != (want == 1) {
				t.Fatalf("login timestamp changed independently of session: %v %v", touched, err)
			}
			var count int
			if err := owner.QueryRowContext(ctx, `SELECT count(*) FROM public.auth_session WHERE user_id=$1`, a.account).Scan(&count); err != nil || count != want {
				t.Fatalf("sessions=%d want=%d: %v", count, want, err)
			}
		})
	}
}

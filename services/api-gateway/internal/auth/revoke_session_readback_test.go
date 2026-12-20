package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type failedDeviceReadback struct{ *MemoryStore }

func (failedDeviceReadback) ListSessions(context.Context, string, string, string, time.Time) ([]DeviceSession, error) {
	// 模拟游标返回第一条记录后失败，列表不完整，不能用它判断当前会话。
	return []DeviceSession{{ID: "partial"}}, errors.New("synthetic session read failure")
}

func TestRevokeSessionReadbackPreservesOtherDevice(t *testing.T) {
	for _, tc := range []struct {
		name          string
		current, fail bool
	}{
		{"other-device", false, false}, {"current-device", true, false}, {"partial-read", false, true}, {"current-partial-read", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewMemoryStore()
			actor := User{ID: "teacher", TenantID: "school", TenantCode: "demo", Username: "teacher", Status: "active"}
			store.AddUser(UserWithPassword{User: actor})
			ctx := WithUser(t.Context(), actor)
			now := time.Now().UTC()
			makeDevice := func(token string) string {
				s, err := store.CreateSession(ctx, CreateSessionInput{TenantID: actor.TenantID, UserID: actor.ID, SessionType: SessionTypeStandard, TokenHash: HashToken(token), ExpiresAt: now.Add(time.Hour)})
				if err != nil {
					t.Fatal(err)
				}
				return s.ID
			}
			current, other := makeDevice("current"), makeDevice("other")
			target, revoked, kept := other, "other", "current"
			if tc.current {
				target, revoked, kept = current, "current", "other"
			}
			var repo Store = store
			if tc.fail {
				repo = failedDeviceReadback{store}
			}
			h := NewHandler(repo, time.Hour)
			r := httptest.NewRequestWithContext(ctx, http.MethodDelete, "/api/v1/auth/sessions/"+target, nil)
			r.SetPathValue("id", target)
			r.AddCookie(&http.Cookie{Name: DefaultSessionCookieName, Value: "current"})
			rec := httptest.NewRecorder()
			h.RevokeSession(rec, r)
			cookies := rec.Result().Cookies()
			if rec.Code != http.StatusOK {
				t.Fatalf("revoke status=%d", rec.Code)
			}
			if tc.current && !tc.fail {
				if len(cookies) != 1 || cookies[0].Name != DefaultSessionCookieName || cookies[0].MaxAge >= 0 {
					t.Fatal("confirmed current revocation must clear cookie")
				}
			} else if len(cookies) != 0 {
				t.Fatal("cleared cookie without confirming current session absence")
			}
			if _, err := store.FindUserBySession(ctx, HashToken(revoked), now); !errors.Is(err, ErrUnauthenticated) {
				t.Fatalf("revoked device still authenticated: %v", err)
			}
			if u, err := store.FindUserBySession(ctx, HashToken(kept), now); err != nil || u.ID != actor.ID {
				t.Fatalf("other session lost: %v", err)
			}
			if events := store.Audits(); len(events) != 1 || events[0].Action != "auth.session_revoked" || events[0].TargetID != target {
				t.Fatal("wrong device revocation audit")
			}
		})
	}
}

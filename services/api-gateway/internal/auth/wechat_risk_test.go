package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func issueWechatRiskTestSession(t *testing.T, handler *Handler, store *MemoryStore, public bool, deviceToken string) LoginResult {
	t.Helper()
	user, err := store.FindUserByID(t.Context(), "wechat-tenant", "wechat-user")
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/auth/wechat/session", nil)
	request.RemoteAddr = "203.0.113.20:4567"
	request.Header.Set("User-Agent", "synthetic-wechat-browser")
	if deviceToken != "" {
		request.AddCookie(&http.Cookie{Name: handler.deviceCookieName, Value: deviceToken})
	}
	challenge := authorizedMemoryWechatChallenge(t, store, public)
	result, err := handler.issueWechatSession(request, user, challenge)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestWechatLoginPersistsSharedRiskDecisionWithoutIncreasingAuthLevel(t *testing.T) {
	handler, store := wechatTestHandler(t)
	now := time.Now().UTC()
	for i := range 3 {
		if err := store.RecordRiskEvent(t.Context(), RiskEvent{
			TenantID: "wechat-tenant", UserID: "wechat-user", Purpose: RiskPurposeLogin,
			UserAgentHash: hashUserAgent("previous-browser"), IPPrefix: "198.51.100.0/24",
			OccurredAt: now.Add(-time.Duration(i+1) * time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
	}
	for range 5 {
		if err := store.Audit(t.Context(), AuditEvent{
			TenantID: "wechat-tenant", ActorID: "wechat-user", Action: "auth.login_failed",
		}); err != nil {
			t.Fatal(err)
		}
	}
	result := issueWechatRiskTestSession(t, handler, store, false, "")
	user, err := store.FindUserBySession(t.Context(), HashToken(result.Token), now)
	if err != nil || user.CurrentRiskLevel != RiskLevelHigh || user.CurrentRiskAction != RiskActionStepUp || user.RiskPolicyVersion != RiskPolicyVersionV1 || user.CurrentAuthLevel != 1 {
		t.Fatalf("wechat bypassed shared risk or raised auth level: user=%#v error=%v", user, err)
	}
	events := store.RiskEvents()
	latest := events[len(events)-1]
	if len(events) != 4 || latest.Score < 60 || latest.Action != RiskActionStepUp || latest.PolicyVersion != RiskPolicyVersionV1 || latest.UserAgentHash != hashUserAgent("synthetic-wechat-browser") || latest.IPPrefix != "203.0.113.0/24" {
		t.Fatalf("shared risk evidence was not persisted: %#v", latest)
	}
	if latest.DeviceTrusted {
		t.Fatal("wechat login must not create trusted authentication evidence")
	}
}

func TestWechatLoginRecognizesObservedDeviceButPublicDeviceIgnoresIt(t *testing.T) {
	handler, store := wechatTestHandler(t)
	first := issueWechatRiskTestSession(t, handler, store, false, "")
	if first.DeviceToken == "" {
		t.Fatal("successful private-device observation did not return a persisted device token")
	}
	device := store.devices[HashToken(first.DeviceToken)]
	if device.AssuranceLevel != 1 || device.TrustBasis != "wechat_observed" {
		t.Fatalf("wechat observation claimed stronger credentials: %#v", device)
	}
	second := issueWechatRiskTestSession(t, handler, store, false, first.DeviceToken)
	if second.DeviceToken != "" {
		t.Fatal("recognized device unexpectedly rotated its token")
	}
	public := issueWechatRiskTestSession(t, handler, store, true, first.DeviceToken)
	events := store.RiskEvents()
	if len(events) != 3 || !events[1].DeviceRecognized || events[1].DeviceTrusted || events[2].DeviceRecognized || public.DeviceToken != "" || public.User.CurrentSessionType != SessionTypePublicDevice {
		t.Fatalf("device evidence crossed public-device boundary: events=%#v public=%#v", events, public)
	}
}

func TestWechatLoginRiskStoreFailureUsesExistingNeutralDegradation(t *testing.T) {
	handler, store := wechatTestHandler(t)
	handler.loginService.risk = degradedRiskEvaluator{}
	result := issueWechatRiskTestSession(t, handler, store, false, "")
	if result.User.CurrentRiskLevel != RiskLevelLow || result.User.CurrentRiskAction != RiskActionAllow || result.User.RiskPolicyVersion != RiskPolicyVersionV1 {
		t.Fatalf("risk dependency failure changed login fallback: %#v", result.User)
	}
	for _, event := range store.Audits() {
		if event.Action == "auth.risk_evaluation_degraded" {
			return
		}
	}
	t.Fatal("risk dependency failure lost its degradation audit")
}

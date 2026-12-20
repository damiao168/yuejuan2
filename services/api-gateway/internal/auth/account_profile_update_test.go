package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const accountProfileBody = `{"display_name":" Updated ","employee_no":"T-1","expected_display_name":"Original","expected_employee_no":"T-1","expected_phone_masked":"138****8000"}`

func accountProfileFixture(t *testing.T) (*MemoryStore, User) {
	t.Helper()
	store := NewMemoryStore()
	actor := User{ID: "self", TenantID: "tenant", TenantCode: "demo", Username: "teacher", DisplayName: "Original", Status: "active", Roles: []string{"teacher"}}
	store.AddUser(UserWithPassword{User: actor, EmployeeNo: "T-1", PhoneNormalized: "+8613800138000", SchoolID: "school", TeachingSubjects: []string{"mathematics", "physics"}, PasswordHash: "private-hash"})
	store.AddUser(UserWithPassword{User: User{ID: "other", TenantID: actor.TenantID, TenantCode: actor.TenantCode, Username: "colleague", DisplayName: "Other", Status: "active"}, EmployeeNo: "T-2", PhoneNormalized: "+8613900139000"})
	for _, token := range []string{"current", "second"} {
		if _, err := store.CreateSession(t.Context(), CreateSessionInput{
			TenantID: actor.TenantID, UserID: actor.ID, TokenHash: HashToken(token), ExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	store.devices["device"] = memoryDeviceBinding{TenantID: actor.TenantID, UserID: actor.ID}
	store.activations["activation"] = memoryActivation{TenantID: actor.TenantID, UserID: actor.ID}
	store.recoveries["recovery"] = memoryRecovery{TenantID: actor.TenantID, UserID: actor.ID}
	return store, actor
}

func patchAccountProfile(t *testing.T, store *MemoryStore, actor User, body string) *httptest.ResponseRecorder {
	t.Helper()
	// 故意在请求上下文与 URL 中给出不同目标。处理器只能使用会话中的用户和租户。
	r := httptest.NewRequestWithContext(WithUser(t.Context(), actor), http.MethodPatch, "/api/v1/auth/profile?user_id=other&tenant_id=foreign", strings.NewReader(body))
	r.AddCookie(&http.Cookie{Name: DefaultSessionCookieName, Value: "current"})
	w := httptest.NewRecorder()
	NewHandler(store, 0).UpdateAccountProfile(w, r)
	return w
}

func TestAccountProfileUpdatePreservesAccountAndSessionsOnRename(t *testing.T) {
	store, actor := accountProfileFixture(t)
	w := patchAccountProfile(t, store, actor, accountProfileBody)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("rename status=%d headers=%v body=%s", w.Code, w.Header(), w.Body)
	}
	var result struct {
		Profile AccountProfile `json:"profile"`
		Changed *bool          `json:"login_identity_changed"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	p := result.Profile
	if result.Changed == nil || *result.Changed || p.ID != actor.ID || p.Username != "teacher" || p.SchoolID != "school" || p.DisplayName != "Updated" ||
		p.EmployeeNo != "T-1" || p.PhoneMasked != "138****8000" || !slices.Equal(p.TeachingSubjects, []string{"mathematics", "physics"}) || !slices.Equal(p.Roles, actor.Roles) {
		t.Fatalf("unexpected profile: %s", w.Body)
	}
	if strings.Contains(w.Body.String(), "13800138000") || strings.Contains(w.Body.String(), "private-hash") {
		t.Fatal("personal credentials leaked")
	}
	other, err := store.FindUserByID(t.Context(), actor.TenantID, "other")
	if err != nil || other.DisplayName != "Other" {
		t.Fatal("URL changed the target")
	}
	assertManagedAccountError(t, patchAccountProfile(t, store, actor, accountProfileBody), 409, "managed_user_profile_conflict")
	if len(store.Audits()) != 1 {
		t.Fatal("stale retry wrote another audit")
	}
	// 号码格式变化不等于更换号码，即使显式重填也要保留会话。
	body := strings.Replace(accountProfileBody, "Original", "Updated", 1)
	body = strings.Replace(body, "{", `{"phone":"138-0013-8000",`, 1)
	if retry := patchAccountProfile(t, store, actor, body); retry.Code != 200 || retry.Header().Get("Set-Cookie") != "" {
		t.Fatalf("same phone: %d %s", retry.Code, retry.Body)
	}
	user, err := store.FindUserByID(t.Context(), actor.TenantID, actor.ID)
	if err != nil || user.SecurityEpoch != 1 || user.PhoneNormalized != "+8613800138000" || len(store.sessions) != 2 || len(store.devices) != 1 {
		t.Fatal("rename or normalized phone edit invalidated credentials")
	}
}

func TestAccountProfileUpdateRevokesCredentialsOnAliasChange(t *testing.T) {
	for _, tc := range []struct{ name, employee, phone string }{
		{"new employee number", "T-3", ""},
		{"clear employee number", "", ""},
		// 掩码相同也要基于完整号码撤销凭据，且不能让已通过中间件的旧请求继续提交。
		{"same mask different phone", "T-1", "13899998000"},
		{"both aliases", "T-3", "13700137000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, actor := accountProfileFixture(t)
			body := strings.Replace(accountProfileBody, "T-1", tc.employee, 1)
			phone := "+8613800138000"
			if tc.phone != "" {
				body = strings.Replace(body, "{", `{"phone":"`+tc.phone+`",`, 1)
				phone = "+86" + tc.phone
			}
			w := patchAccountProfile(t, store, actor, body)
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"login_identity_changed":true`) {
				t.Fatalf("change status=%d body=%s", w.Code, w.Body)
			}
			cookies := w.Result().Cookies()
			if len(cookies) != 2 || cookies[0].Name != DefaultSessionCookieName || cookies[0].MaxAge >= 0 || cookies[1].MaxAge >= 0 {
				t.Fatalf("expected expired cookies: %+v", cookies)
			}
			user, err := store.FindUserByLogin(t.Context(), actor.TenantCode, phone)
			if err != nil || user.ID != actor.ID || user.EmployeeNo != tc.employee || user.SecurityEpoch != 2 || user.PasswordHash != "private-hash" ||
				len(store.sessions) != 0 || len(store.devices) != 0 || store.activations["activation"].UsedAt.IsZero() || store.recoveries["recovery"].UsedAt.IsZero() {
				t.Fatalf("wrong account or stale credentials: %v", err)
			}
			assertManagedAccountError(t, patchAccountProfile(t, store, actor, body), 401, "unauthenticated")
			events, err := store.ListAudits(t.Context(), actor.TenantID, AuditFilter{})
			if err != nil {
				t.Fatal(err)
			}
			if len(events) != 1 || events[0].ActorID != actor.ID || events[0].TargetID != actor.ID ||
				events[0].BeforeValue["phone_masked"] != "138****8000" || events[0].AfterValue["phone_masked"] != MaskPhone(phone) {
				t.Fatalf("unexpected audit: %+v", events)
			}
			data, err := json.Marshal(events)
			if err != nil {
				t.Fatal(err)
			}
			for _, number := range []string{"13800138000", strings.TrimPrefix(phone, "+86")} {
				if strings.Contains(string(data), number) || strings.Contains(w.Body.String(), number) {
					t.Fatal("unmasked phone in audit or response")
				}
			}
		})
	}
}

func TestAccountProfileUpdateStudentCannotClaimEmployeeNumber(t *testing.T) {
	store, actor := accountProfileFixture(t)
	student, err := store.FindUserByID(t.Context(), actor.TenantID, actor.ID)
	if err != nil {
		t.Fatal(err)
	}
	student.Roles = []string{"student"}
	student.EmployeeNo = ""
	store.AddUser(student)
	body := strings.ReplaceAll(accountProfileBody, "T-1", "")
	change := strings.Replace(body, `"employee_no":""`, `"employee_no":"T-3"`, 1)
	assertManagedAccountError(t, patchAccountProfile(t, store, student.User, change), 403, "user_profile_forbidden")
	if w := patchAccountProfile(t, store, student.User, body); w.Code != http.StatusOK {
		t.Fatalf("student display name: %d %s", w.Code, w.Body)
	}
}

func TestAccountProfileUpdateRejectsInvalidStaleAndConflictingInputs(t *testing.T) {
	store, actor := accountProfileFixture(t)
	add := func(field string) string { return strings.Replace(accountProfileBody, "{", "{"+field+",", 1) }
	for _, key := range []string{"username", "school_id", "roles", "teaching_subjects", "expected_teaching_subjects", "tenant_id", "user_id", "id", "DISPLAY_NAME"} {
		assertManagedAccountError(t, patchAccountProfile(t, store, actor, add(`"`+key+`":null`)), 400, "invalid_request")
	}
	for _, tc := range []struct {
		body   string
		status int
		code   string
	}{
		{accountProfileBody + "{}", 400, "invalid_request"},
		{strings.Replace(accountProfileBody, `"employee_no":"T-1",`, "", 1), 400, "invalid_request"},
		{strings.Replace(accountProfileBody, `,"expected_phone_masked":"138****8000"`, "", 1), 400, "invalid_request"},
		{strings.Replace(accountProfileBody, "Updated", "", 1), 400, "invalid_request"},
		{strings.Replace(accountProfileBody, "Updated", strings.Repeat("名", 81), 1), 400, "invalid_request"},
		{strings.Replace(accountProfileBody, "T-1", strings.Repeat("1", 65), 1), 400, "invalid_request"},
		{strings.Replace(accountProfileBody, "Updated", strings.Repeat("x", maxAuthJSONBodyBytes), 1), 413, "request_body_too_large"},
		{add(`"phone":null`), 400, "invalid_request"},
		{add(`"phone":""`), 400, "invalid_phone"},
		{add(`"phone":"138****8000"`), 400, "invalid_phone"},
		{strings.Replace(accountProfileBody, "Original", "stale", 1), 409, "managed_user_profile_conflict"},
		{strings.Replace(accountProfileBody, `"expected_employee_no":"T-1"`, `"expected_employee_no":""`, 1), 409, "managed_user_profile_conflict"},
		{strings.Replace(accountProfileBody, "138****8000", "", 1), 409, "managed_user_profile_conflict"},
		{strings.Replace(accountProfileBody, "T-1", "T-2", 1), 409, "identity_exists"},
		{strings.Replace(accountProfileBody, "T-1", "colleague", 1), 409, "identity_exists"},
		{strings.Replace(accountProfileBody, "T-1", "139-0013-9000", 1), 409, "identity_exists"},
		{add(`"phone":"13900139000"`), 409, "identity_exists"},
	} {
		assertManagedAccountError(t, patchAccountProfile(t, store, actor, tc.body), tc.status, tc.code)
	}
	worker := actor
	worker.Roles = []string{"page_processing_worker"}
	assertManagedAccountError(t, patchAccountProfile(t, store, worker, accountProfileBody), 403, "user_profile_forbidden")
	other := actor
	other.ID = "other"
	assertManagedAccountError(t, patchAccountProfile(t, store, other, accountProfileBody), 401, "unauthenticated")
	user, err := store.FindUserByID(t.Context(), actor.TenantID, actor.ID)
	if err != nil || user.DisplayName != "Original" || user.SecurityEpoch != 1 || len(store.sessions) != 2 || len(store.Audits()) != 0 {
		t.Fatal("failed updates modified the original account")
	}
	store.SetTenantStatus(actor.TenantID, "disabled")
	if _, _, err := store.UpdateAccountProfile(t.Context(), actor, HashToken("current"), UpdateAccountProfileInput{DisplayName: "X"}); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("inactive tenant: %v", err)
	}
}

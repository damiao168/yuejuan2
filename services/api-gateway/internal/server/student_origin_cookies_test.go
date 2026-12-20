package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/exam"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/middleware"
	"edugrade-enterprise/services/api-gateway/internal/org"
	"edugrade-enterprise/services/api-gateway/internal/paper"
)

func TestIndependentStudentOriginCookieSession(t *testing.T) {
	const adminHost = "https://admin.school.invalid"
	const studentHost = "https://student.school.invalid"
	const adminCookie = "edugrade_session"
	const studentCookie = "edugrade_student_session"
	const studentDeviceCookie = "edugrade_student_device"

	store := testAuthStore(t)
	hash, err := auth.HashPassword("secret123")
	if err != nil {
		t.Fatal(err)
	}
	store.AddUser(auth.UserWithPassword{
		User: auth.User{
			ID: "student-1", TenantID: "tenant-1", TenantCode: "demo",
			Username: "student", DisplayName: "Student", Status: "active",
			Roles: []string{"student"},
		},
		PasswordHash: hash,
	})

	// 独立域使用同一身份存储，因此要同时检查浏览器不会串发 Cookie、退登只撤销本域会话。
	newGateway := func(sessionCookie, deviceCookie string) http.Handler {
		cfg := testConfig()
		cfg.Auth.SessionCookieName = sessionCookie
		cfg.Auth.DeviceCookieName = deviceCookie
		cfg.Auth.SessionCookieSecure = true
		cfg.Security.CORSAllowedOrigins = nil
		return NewRouter(cfg, logger.New(io.Discard, "error"), nil, store, org.NewMemoryStore(), exam.NewMemoryStore(), paper.NewMemoryStore())
	}
	admin := newGateway(adminCookie, "edugrade_device")
	student := newGateway(studentCookie, studentDeviceCookie)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}

	send := func(gateway http.Handler, host, method, path, body string, csrf bool, wantStatus int) *http.Response {
		t.Helper()
		req := httptest.NewRequest(method, host+"/api/v1/auth/"+path, strings.NewReader(body))
		for _, cookie := range jar.Cookies(req.URL) {
			req.AddCookie(cookie)
		}
		req.Header.Set("Origin", host)
		req.Header.Set("Content-Type", "application/json")
		if csrf {
			req.Header.Set(middleware.CSRFHeaderName, "1")
		}
		rec := httptest.NewRecorder()
		gateway.ServeHTTP(rec, req)
		if rec.Code != wantStatus {
			t.Fatalf("%s %s/%s: status %d, want %d: %s", method, host, path, rec.Code, wantStatus, rec.Body)
		}
		res := rec.Result()
		t.Cleanup(func() { _ = res.Body.Close() })
		jar.SetCookies(req.URL, res.Cookies())
		return res
	}
	assertSession := func(res *http.Response, name string) *http.Cookie {
		t.Helper()
		for _, cookie := range res.Cookies() {
			if cookie.Name == name {
				if cookie.Domain != "" || cookie.Path != "/api/v1" || !cookie.Secure ||
					!cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Value == "" {
					t.Fatalf("%s cookie scope or attributes are invalid", name)
				}
				return cookie
			}
		}
		t.Fatalf("response did not issue %s", name)
		return nil
	}
	assertIdentity := func(gateway http.Handler, host, username, sessionType string) {
		t.Helper()
		res := send(gateway, host, http.MethodGet, "me", "", false, http.StatusOK)
		var payload struct {
			User auth.User `json:"user"`
		}
		if err := json.NewDecoder(res.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.User.Username != username || payload.User.CurrentSessionType != sessionType {
			t.Fatalf("identity for %s: username=%q session=%q", host, payload.User.Username, payload.User.CurrentSessionType)
		}
	}

	adminLogin := send(admin, adminHost, http.MethodPost, "login",
		`{"tenant_code":"demo","identifier":"teacher","password":"secret123"}`, true, http.StatusOK)
	adminSession := assertSession(adminLogin, adminCookie)
	send(student, studentHost, http.MethodGet, "me", "", false, http.StatusUnauthorized)
	studentLogin := send(student, studentHost, http.MethodPost, "login",
		`{"tenant_code":"demo","identifier":"student","password":"secret123","public_device":true}`, true, http.StatusOK)
	studentSession := assertSession(studentLogin, studentCookie)
	if studentSession.MaxAge != 0 || !studentSession.Expires.IsZero() {
		t.Fatal("student public-device login persisted its session cookie")
	}
	if adminSession.Value == studentSession.Value {
		t.Fatal("student and management logins received the same session")
	}
	assertIdentity(admin, adminHost, "teacher", auth.SessionTypeStandard)
	assertIdentity(student, studentHost, "student", auth.SessionTypePublicDevice)

	send(student, studentHost, http.MethodPost, "logout", "", false, http.StatusForbidden)
	assertIdentity(student, studentHost, "student", auth.SessionTypePublicDevice)
	logout := send(student, studentHost, http.MethodPost, "logout", "", true, http.StatusOK)
	cleared := logout.Cookies()
	if len(cleared) != 1 || cleared[0].Name != studentCookie || cleared[0].MaxAge >= 0 {
		t.Fatal("student logout must clear the student session cookie")
	}
	send(student, studentHost, http.MethodGet, "me", "", false, http.StatusUnauthorized)
	assertIdentity(admin, adminHost, "teacher", auth.SessionTypeStandard)
}

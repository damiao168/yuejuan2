package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/platformschools"
)

func TestPlatformSchoolRoutesRequirePlatformRoleAndTenantManage(t *testing.T) {
	const schoolTenantID = "11111111-1111-1111-1111-111111111111"
	paths := []string{
		"/api/v1/platform/schools",
		"/api/v1/platform/schools/" + schoolTenantID,
		"/api/v1/platform/schools/" + schoolTenantID + "/members",
		"/api/v1/platform/schools/" + schoolTenantID + "/usage",
		"/api/v1/platform/schools/" + schoolTenantID + "/model-health",
		"/api/v1/platform/schools/" + schoolTenantID + "/activity",
	}
	t.Run("unauthenticated", func(t *testing.T) {
		router := NewRouterWithApplicationStores(testConfig(), logger.New(io.Discard, "error"), nil, files.NewMemoryObjectStorage(), NewMemoryApplicationStores())
		for _, path := range paths {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
			if response.Code != http.StatusUnauthorized {
				t.Errorf("GET %s: got %d, want %d: %s", path, response.Code, http.StatusUnauthorized, response.Body.String())
			}
		}
	})
	cases := []platformSchoolRoleCase{
		{"platform administrator", auth.PlatformTenantID, "platform", "platform_admin", []string{"tenant:manage"}, http.StatusOK},
		{"platform without permission", auth.PlatformTenantID, "platform", "platform_admin", nil, http.StatusForbidden},
		{"platform role outside platform tenant", schoolTenantID, "school", "platform_admin", []string{"tenant:manage"}, http.StatusForbidden},
		{"tenant administrator with permission", schoolTenantID, "school", "tenant_admin", []string{"tenant:manage"}, http.StatusForbidden},
		{"school administrator with permission", schoolTenantID, "school", "school_admin", []string{"tenant:manage"}, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertPlatformSchoolRoleCase(t, paths, schoolTenantID, tc)
		})
	}
}

type platformSchoolRoleCase struct {
	name                       string
	tenantID, tenantCode, role string
	permissions                []string
	want                       int
}

// 平台角色、平台租户和 tenant:manage 必须同时满足；逐条原路由保留拒绝状态检查。
func assertPlatformSchoolRoleCase(t *testing.T, paths []string, schoolTenantID string, tc platformSchoolRoleCase) {
	t.Helper()
	passwordHash, err := auth.HashPassword("secret123")
	if err != nil {
		t.Fatal(err)
	}
	authStore := auth.NewMemoryStore()
	account := auth.UserWithPassword{User: auth.User{
		ID: "22222222-2222-2222-2222-222222222222", TenantID: tc.tenantID, TenantCode: tc.tenantCode,
		Username: "admin", DisplayName: "Administrator", Status: "active", Roles: []string{tc.role}, Permissions: tc.permissions,
		DataScope: map[string]any{"scope": "tenant"},
	}, PasswordHash: passwordHash}
	if tc.role == "school_admin" {
		// 学校管理员先具备有效的本校作用域，才能验证请求确实被平台身份守卫拒绝。
		account.DataScope = map[string]any{"scope": "school"}
		account.SchoolID = "33333333-3333-3333-3333-333333333333"
	}
	authStore.AddUser(account)
	stores := NewMemoryApplicationStores()
	stores.Identity.Auth = authStore
	schools := platformschools.NewMemoryStore()
	schools.PutSchool(platformschools.PlatformSchoolSummary{
		TenantID: schoolTenantID, SchoolID: "33333333-3333-3333-3333-333333333333", Name: "学校", Code: "school", Status: "active", CreatedAt: time.Now().UTC(),
	})
	stores.PlatformSchools = schools
	router := NewRouterWithApplicationStores(testConfig(), logger.New(io.Discard, "error"), nil, files.NewMemoryObjectStorage(), stores)
	loginBody, _ := json.Marshal(map[string]string{"tenant_code": tc.tenantCode, "username": "admin", "password": "secret123"})
	login := httptest.NewRecorder()
	router.ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/api/v1/auth/token", bytes.NewReader(loginBody)))
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d %s", login.Code, login.Body.String())
	}
	var token struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(login.Body.Bytes(), &token); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Authorization", "Bearer "+token.AccessToken)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != tc.want {
			t.Errorf("GET %s: got %d, want %d: %s", path, response.Code, tc.want, response.Body.String())
		}
	}
	// 空命令仅用于区分平台守卫的拒绝和通过守卫后的输入校验。
	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/tenants"},
		{http.MethodPatch, "/api/v1/tenants/" + schoolTenantID},
	} {
		request := httptest.NewRequest(route.method, route.path, strings.NewReader("{}"))
		request.Header.Set("Authorization", "Bearer "+token.AccessToken)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		want := http.StatusForbidden
		if tc.want == http.StatusOK {
			want = http.StatusBadRequest
		}
		if response.Code != want {
			t.Errorf("%s %s returned %d, want %d: %s", route.method, route.path, response.Code, want, response.Body.String())
		}
		if tc.tenantID != auth.PlatformTenantID && !strings.Contains(response.Body.String(), `"code":"platform_tenant_required"`) {
			t.Errorf("%s did not reject the request at the platform guard: %s", route.method, response.Body.String())
		}
	}
}

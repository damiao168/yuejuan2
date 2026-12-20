package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"edugrade-enterprise/services/api-gateway/internal/org"
)

func TestModelProviderPolicyTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	e2eActivatePostgresUsers(t, admin, "platform", []string{"platform_admin"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	demo := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	platform := e2eLoginWithTenant(t, router, "platform", "platform_admin", "ChangeMe123!")
	worker := e2eImageQualityWorkerToken(t, admin, router)
	tenantID := provisionModelPolicyTenant(t, router, platform)
	_ = e2eLoginWithTenant(t, router, "provider-policy-rls-school", "policy_admin", "SyntheticAdmin123!")

	ctx := t.Context()
	var policies, administrators, platformAudits int
	if err := admin.QueryRowContext(ctx, `
SELECT (SELECT count(*) FROM tenant_model_policy WHERE tenant_id=$1 AND policy_key='default'),
       (SELECT count(*) FROM app_user WHERE tenant_id=$1 AND username='policy_admin'),
       (SELECT count(*) FROM audit_log a JOIN app_user u ON u.id=a.actor_id AND u.tenant_id=a.tenant_id
        WHERE a.target_id=$1 AND a.tenant_id=$2 AND a.action='org.tenant_created' AND u.username='platform_admin')
`, tenantID, auth.PlatformTenantID).Scan(&policies, &administrators, &platformAudits); err != nil ||
		policies != 1 || administrators != 1 || platformAudits != 1 {
		t.Fatalf("开户应只留下一个默认策略和管理员，并以平台用户审计: policy=%d admin=%d audit=%d err=%v",
			policies, administrators, platformAudits, err)
	}

	store := modelgovernance.NewPostgresStore(runtime)
	addProvider := func(tenant string) string {
		t.Helper()
		item, err := store.CreateProvider(db.WithTenant(ctx, tenant), tenant, "", modelgovernance.ProviderInput{
			Key: "synthetic-shared-provider", DisplayName: "Synthetic policy provider",
			Kind: modelgovernance.ProviderLocal, AdapterType: "local_llama_cpp", Region: "on_premise",
			DataPolicy: modelgovernance.DataPolicy{RetentionMode: "no_store"}, Status: "active",
		})
		if err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	providerID := addProvider(tenantID)
	platformProviderID := addProvider(auth.PlatformTenantID)
	const providersPath = "/api/v1/model-providers"
	const policyPath = "/api/v1/model-policy"
	target := "?tenant_id=" + tenantID
	for _, path := range []string{providersPath, policyPath} {
		e2eExpectStatus(t, router, http.MethodGet, path+target, demo, "", http.StatusForbidden)
		e2eExpectStatus(t, router, http.MethodGet, path+target, worker, "", http.StatusForbidden)
	}

	// 代管和平台默认清单包含相同的供应商键，按 ID 和所有者验证单连接回到正确作用域。
	checkProvider := func(suffix, tenant, id string) {
		t.Helper()
		items := e2eGetJSON(t, router, providersPath+suffix, platform, http.StatusOK)["providers"].([]any)
		var found bool
		for _, raw := range items {
			entry := raw.(map[string]any)
			if entry["tenant_id"] != tenant {
				t.Fatalf("供应商清单含有其他租户: %#v", entry)
			}
			found = found || entry["id"] == id && entry["provider_key"] == "synthetic-shared-provider"
		}
		if !found {
			t.Fatalf("供应商清单缺少 %s: %#v", id, items)
		}
	}
	checkProvider(target, tenantID, providerID)
	checkProvider("", auth.PlatformTenantID, platformProviderID)
	policy := e2eGetJSON(t, router, policyPath+target, platform, http.StatusOK)["policy"].(map[string]any)
	if policy["tenant_id"] != tenantID || policy["mode"] != "local_only" || policy["version"] != float64(1) ||
		policy["external_enabled"] != false || policy["fallback_mode"] != "manual_only" {
		t.Fatalf("开户默认策略无效: %#v", policy)
	}
	change := story056JSON(t, modelgovernance.PolicyUpdateInput{
		DisplayName: "Synthetic school policy", Mode: modelgovernance.ModeLocalOnly, FallbackMode: "manual_only",
		ExpectedVersion: 1, Reason: "Synthetic policy update",
	})
	e2eExpectStatus(t, router, http.MethodPut, policyPath+target, demo, change, http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodPut, policyPath+target, platform, change, http.StatusOK)
	e2eExpectStatus(t, router, http.MethodPut, policyPath+target, platform, change, http.StatusConflict)
	updated := e2eGetJSON(t, router, policyPath+target, platform, http.StatusOK)["policy"].(map[string]any)
	platformPolicy := e2eGetJSON(t, router, policyPath, platform, http.StatusOK)["policy"].(map[string]any)
	if updated["version"] != float64(2) || updated["display_name"] != "Synthetic school policy" ||
		platformPolicy["tenant_id"] != auth.PlatformTenantID || platformPolicy["version"] != float64(1) {
		t.Fatalf("策略更新未限于目标租户: school=%#v platform=%#v", updated, platformPolicy)
	}
	if _, err := store.GetPolicy(db.WithTenant(ctx, auth.PlatformTenantID), tenantID); !errors.Is(err, modelgovernance.ErrNotFound) {
		t.Fatalf("平台默认连接不能直接读取学校策略: %v", err)
	}
	t.Run("platform and school audit scopes", func(t *testing.T) {
		// 上面的越权请求和版本冲突都不能多写一笔。HTTP 成功也不能证明操作人审计已落库。
		checkPlatformChangeAudits(t, runtime, tenantID, policy["id"].(string), "strong.tenant_model_policy.update", "model.policy_updated", 1)
		tenants := org.NewPostgresStore(runtime)
		for _, caller := range []string{"", tenantID} {
			if _, err := tenants.UpdateTenantStatus(db.WithTenant(t.Context(), caller), tenantID, "disabled"); !errors.Is(err, auth.ErrForbidden) {
				t.Fatalf("非平台作用域 %q 可以更新租户或返回错误类型不符: %v", caller, err)
			}
		}
		path := "/api/v1/tenants/" + tenantID
		e2eExpectStatus(t, router, http.MethodPatch, path, demo, `{"status":"disabled"}`, http.StatusForbidden)
		for index, status := range []string{"disabled", "active"} {
			result := e2ePostJSON(t, router, http.MethodPatch, path, platform, story056JSON(t, map[string]string{"status": status}), http.StatusOK)
			if tenant := result["tenant"].(map[string]any); tenant["id"] != tenantID || tenant["status"] != status {
				t.Fatalf("平台更新目标租户失败: %#v", tenant)
			}
			checkPlatformChangeAudits(t, runtime, tenantID, tenantID, "strong.tenant.update", "org.tenant_updated", index+1)
		}
	})
	t.Run("material approval reads scoped provider and policy", func(t *testing.T) {
		testReferenceImageModelApprovalRLS(t, modelgovernance.NewPostgresStore(admin), store, tenantID)
	})
}

// 在同一受限连接上交替检查两条审计链。查询不按租户过滤，避免业务条件掩盖 RLS 泄漏。
func checkPlatformChangeAudits(t *testing.T, runtime *sql.DB, tenantID, targetID, strongAction, platformAction string, want int) {
	t.Helper()
	for _, scope := range []struct {
		tenant           string
		strong, platform int
	}{{tenantID, want, 0}, {auth.PlatformTenantID, 0, want}, {"", 0, 0}} {
		var total, strong, platform int
		err := runtime.QueryRowContext(db.WithTenant(t.Context(), scope.tenant), `
SELECT count(*),
       count(*) FILTER (WHERE a.action=$2 AND a.tenant_id=$4 AND a.actor_id IS NULL),
       count(*) FILTER (WHERE a.action=$3 AND a.tenant_id=$5 AND u.username='platform_admin')
FROM public.audit_log a LEFT JOIN public.app_user u ON u.tenant_id=a.tenant_id AND u.id=a.actor_id
WHERE a.target_id=$1 AND a.action IN ($2,$3)`, targetID, strongAction, platformAction, tenantID, auth.PlatformTenantID).Scan(&total, &strong, &platform)
		if err != nil || total != scope.strong+scope.platform || strong != scope.strong || platform != scope.platform {
			t.Fatalf("%s 租户 %q 可见审计总数=%d 强审计=%d 平台审计=%d 期望=%d/%d: %v",
				platformAction, scope.tenant, total, strong, platform, scope.strong, scope.platform, err)
		}
	}
}

func provisionModelPolicyTenant(t *testing.T, router http.Handler, platform string) string {
	t.Helper()
	const body = `{"name":"Synthetic policy school","code":"provider-policy-rls-school","admin_username":"policy_admin",
		"admin_display_name":"Synthetic policy manager","admin_password":"SyntheticAdmin123!"}`
	results := make(chan *httptest.ResponseRecorder, 2)
	start := make(chan struct{})
	// 两个请求同时争用同一个租户码。业务唯一约束决定结果，失败请求不能创建额外策略或管理员。
	for range 2 {
		go func() {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+platform)
			rec := httptest.NewRecorder()
			<-start
			router.ServeHTTP(rec, req)
			results <- rec
		}()
	}
	close(start)
	var tenantID string
	var denied int
	for range 2 {
		rec := <-results
		switch {
		case rec.Code == http.StatusCreated:
			var result struct {
				Tenant struct {
					ID string `json:"id"`
				} `json:"tenant"`
			}
			if err := json.NewDecoder(rec.Body).Decode(&result); err != nil || result.Tenant.ID == "" || tenantID != "" {
				t.Fatalf("重复开户应只成功一次: result=%#v err=%v", result, err)
			}
			tenantID = result.Tenant.ID
		case rec.Code == http.StatusInternalServerError && rec.Header().Get(httpx.ErrorCodeHeader) == "tenant_create_failed":
			denied++
		default:
			t.Fatalf("开户返回意外状态: %d %s", rec.Code, rec.Body)
		}
	}
	if tenantID == "" || denied != 1 {
		t.Fatalf("开户应有一次成功和一次重复拒绝: tenant=%q denied=%d", tenantID, denied)
	}
	return tenantID
}

package server

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
)

func TestSandboxApprovalTenantRLSWithPostgresTestDatabase(t *testing.T) {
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

	ctx := t.Context()
	var tenantID string
	if err := admin.QueryRowContext(ctx, `SELECT id::text FROM tenant WHERE code='demo'`).Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	// 仅准备配置元数据和占位密文。审批和删除走真实路由，不调用供应商。
	addModel := func(tenant, name string) string {
		t.Helper()
		var id string
		if err := admin.QueryRowContext(ctx, `
INSERT INTO managed_model_api_config(id,tenant_id,provider_key,display_name,adapter_type,base_url,model_name,
  model_version,region,credential_ciphertext,credential_nonce)
VALUES(gen_random_uuid(),$1,'aliyun',$2,'dashscope_native','https://example.test/v1',$2,'v1','cn',
  decode(repeat('ab',16),'hex'),decode(repeat('cd',12),'hex'))
RETURNING id::text`, tenant, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	protected := addModel(tenantID, "synthetic-approved")
	unused := addModel(tenantID, "synthetic-unused")
	platformModel := addModel(auth.PlatformTenantID, "synthetic-platform")

	const approvals = "/api/v1/model-sandbox-approvals"
	const configurations = "/api/v1/platform/model-api-configs/"
	const reason = "复核合成沙箱审批"
	scope := "?tenant_id=" + tenantID
	input := modelgovernance.SandboxApprovalInput{
		ModelConfigID: platformModel, Protocol: modelgovernance.SandboxProtocolDashScopeNative,
		ApprovalReference: "synthetic-sandbox-evidence", ApprovedRegion: "cn",
		SandboxAccount: true, ContractReviewed: true, RetentionReviewed: true,
		DataResidencyReviewed: true, PricingReviewed: true, SyntheticDataOnly: true,
		ExpiresAt: time.Now().UTC().Add(time.Hour), Reason: reason,
	}
	create := func(want int) map[string]any {
		t.Helper()
		return e2ePostJSON(t, router, http.MethodPost, approvals, platform, story056JSON(t, input), want)
	}
	local := create(http.StatusCreated)["approval"].(map[string]any)
	input.TenantID = tenantID
	create(http.StatusNotFound)
	input.ModelConfigID = protected
	target := create(http.StatusCreated)["approval"].(map[string]any)
	targetID := e2eString(t, target, "id")
	localID := e2eString(t, local, "id")
	revokePath := approvals + "/" + targetID + "/revoke"
	revoke := story056JSON(t, modelgovernance.SandboxApprovalRevokeInput{Reason: reason})
	e2eExpectStatus(t, router, http.MethodGet, approvals+"?tenant_id="+auth.PlatformTenantID, demo, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodGet, approvals+scope, worker, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodPost, revokePath, platform, revoke, http.StatusNotFound)
	for _, check := range []struct{ token, url, id string }{
		{platform, approvals + scope, targetID},
		{demo, approvals, targetID},
		{platform, approvals, localID},
	} {
		items := e2eGetJSON(t, router, check.url, check.token, http.StatusOK)["approvals"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["id"] != check.id {
			t.Fatalf("沙箱审批列表返回了其他租户的数据: %#v", items)
		}
	}

	// 同一代管入口删除无引用配置应成功。有仍然有效的审批时必须拒绝，撤销后才允许删除。
	deletePath := configurations + protected + scope
	blocked := e2eExpectStatus(t, router, http.MethodDelete, deletePath, platform, "", http.StatusConflict)
	if blocked.Header().Get(httpx.ErrorCodeHeader) != "managed_model_in_use" {
		t.Fatalf("阻止删除时返回了错误的引用冲突: %s", blocked.Body)
	}
	e2eExpectStatus(t, router, http.MethodDelete, configurations+unused+scope, platform, "", http.StatusNoContent)
	e2eExpectStatus(t, router, http.MethodPost, revokePath+scope, platform, revoke, http.StatusOK)
	e2eExpectStatus(t, router, http.MethodDelete, deletePath, platform, "", http.StatusNoContent)

	// 受限连接池只使用一个连接。代管之后分别恢复平台、学校及无作用域读取。
	for _, check := range []struct {
		tenant  string
		setting string
		count   int
	}{
		{auth.PlatformTenantID, auth.PlatformTenantID, 1},
		{tenantID, tenantID, 1},
		{"", "unscoped", 0},
	} {
		var setting string
		var count int
		if err := runtime.QueryRowContext(db.WithTenant(ctx, check.tenant), `
SELECT current_setting('edugrade.tenant_id',true),
  (SELECT count(*) FROM model_sandbox_approval WHERE id IN ($1,$2))`, localID, targetID).Scan(&setting, &count); err != nil ||
			setting != check.setting || count != check.count {
			t.Fatalf("连接未恢复到本次操作的租户: setting=%q count=%d err=%v", setting, count, err)
		}
	}

	var actorFieldsEmpty bool
	var auditCount int
	if err := admin.QueryRowContext(ctx, `
SELECT a.created_by IS NULL AND a.revoked_by IS NULL AND a.revoked_at IS NOT NULL,
       (SELECT count(*) FROM audit_log l JOIN app_user u ON u.tenant_id=l.tenant_id AND u.id=l.actor_id
        WHERE l.target_id=a.id AND l.tenant_id=$2 AND u.username='platform_admin'
          AND l.action IN ('model.sandbox_approval_created','model.sandbox_approval_revoked')
          AND l.after_value->>'tenant_id'=a.tenant_id::text)
FROM model_sandbox_approval a WHERE a.id=$1`, targetID, auth.PlatformTenantID).Scan(&actorFieldsEmpty, &auditCount); err != nil ||
		!actorFieldsEmpty || auditCount != 2 {
		t.Fatalf("代管 actor 或平台审计记录不正确: empty=%v audit=%d err=%v", actorFieldsEmpty, auditCount, err)
	}
}

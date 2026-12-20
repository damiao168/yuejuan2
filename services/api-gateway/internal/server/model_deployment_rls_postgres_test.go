package server

import (
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
)

func TestModelDeploymentTenantRLSWithPostgresTestDatabase(t *testing.T) {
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
	cfg, _, value, requested, wrapper := referenceAdmissionFixture()
	cfg.AIService.ProviderKey = "synthetic-deployment-local"
	adminStore := modelgovernance.NewPostgresStore(admin)
	runtimeStore := modelgovernance.NewPostgresStore(runtime)
	addProvider := func(tenant string) string {
		t.Helper()
		provider, err := adminStore.CreateProvider(ctx, tenant, "", modelgovernance.ProviderInput{
			Key: cfg.AIService.ProviderKey, DisplayName: "Synthetic local deployment provider",
			Kind: modelgovernance.ProviderLocal, AdapterType: cfg.AIService.AdapterType, Region: cfg.AIService.DeploymentRegion,
			DataPolicy: modelgovernance.DataPolicy{RetentionMode: "no_store"}, Status: "active",
		})
		if err != nil {
			t.Fatal(err)
		}
		return provider.ID
	}
	addDeployment := func(tenant, provider, key string) string {
		t.Helper()
		deployment, err := runtimeStore.CreateDeployment(db.WithTenant(ctx, tenant), tenant, "", modelgovernance.DeploymentInput{
			ProviderID: provider, Key: key, ModelName: key, ModelVersion: requested.ModelVersion,
			Region: cfg.AIService.DeploymentRegion, CapabilityProfile: cfg.AIService.CapabilityProfile,
			Modalities: []string{"image"}, CapabilityPolicy: map[string]any{"math_wrapper_hash": wrapper},
			PricingPolicy: map[string]any{"meter": "not_configured"}, Status: "shadow_only", HealthState: "available",
		})
		if err != nil {
			t.Fatal(err)
		}
		return deployment.ID
	}
	providerID := addProvider(tenantID)
	demoDeployment := addDeployment(tenantID, providerID, cfg.AIService.DeploymentKey)
	comparisonDeployment := addDeployment(tenantID, providerID, cfg.AIService.DeploymentKey+"-comparison")
	platformDeployment := addDeployment(auth.PlatformTenantID, addProvider(auth.PlatformTenantID), cfg.AIService.DeploymentKey)

	// 两个租户的部署键相同；检查实际返回的租户和部署 ID，再复用单连接回到平台范围。
	const path = "/api/v1/model-deployments"
	list := func(token, suffix, tenant, wantID string) {
		t.Helper()
		items := e2eGetJSON(t, router, path+suffix, token, http.StatusOK)["deployments"].([]any)
		var found bool
		for _, item := range items {
			entry := item.(map[string]any)
			if entry["tenant_id"] != tenant {
				t.Fatalf("部署清单含有其他租户记录: %#v", entry)
			}
			found = found || entry["deployment_key"] == cfg.AIService.DeploymentKey && entry["id"] == wantID
		}
		if !found {
			t.Fatalf("读取不到目标部署 %s: %#v", wantID, items)
		}
	}
	target := "?tenant_id=" + tenantID
	e2eExpectStatus(t, router, http.MethodGet, path+"?tenant_id="+auth.PlatformTenantID, demo, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodGet, path+target, worker, "", http.StatusForbidden)
	list(demo, "", tenantID, demoDeployment)
	list(platform, target, tenantID, demoDeployment)
	list(platform, "", auth.PlatformTenantID, platformDeployment)
	if items, err := runtimeStore.ListDeployments(ctx, tenantID); err != nil || len(items) != 0 {
		t.Fatalf("无租户作用域不应读到学校部署: %#v, %v", items, err)
	}

	tenantCtx := db.WithTenant(ctx, tenantID)
	run := stageModelApprovalEvaluation(t, tenantCtx, runtimeStore, tenantID, "synthetic-deployment-image-evaluation", "image",
		requested.PromptVersion, value.Rubric.Version, modelgovernance.EvaluationCandidateInput{DeploymentID: demoDeployment},
		modelgovernance.EvaluationCandidateInput{DeploymentID: comparisonDeployment})
	if _, err := runtimeStore.CreateModelApproval(tenantCtx, tenantID, "", modelgovernance.ModelApprovalInput{
		EvaluationRunID: run.ID, DeploymentID: demoDeployment, ManualReviewRate: 0.1,
		DecisionReference: "synthetic-deployment-image-approval", ExpiresAt: time.Now().UTC().Add(time.Hour), Reason: "Synthetic image approval",
	}); err != nil {
		t.Fatal(err)
	}

	// 材料预检继承任务租户。保留审批不变并停用实际部署，确认即使有审批也不能继续使用该部署。
	preflight := referenceImagePreflight(cfg, runtimeStore)
	if err := preflight(tenantCtx, tenantID, value, requested, wrapper); err != nil {
		t.Fatalf("任务租户的已批准图像部署应可读: %v", err)
	}
	platformCtx := db.WithTenant(ctx, auth.PlatformTenantID)
	if err := preflight(platformCtx, tenantID, value, requested, wrapper); !errors.Is(err, modelgovernance.ErrModelNotApproved) {
		t.Fatalf("其他租户的作用域不应读取该任务部署: %v", err)
	}
	disabled := modelgovernance.DeploymentStateInput{Status: "disabled", HealthState: "disabled", Reason: "Synthetic deployment pause"}
	if _, err := runtimeStore.UpdateDeploymentState(platformCtx, tenantID, demoDeployment, disabled); !errors.Is(err, modelgovernance.ErrNotFound) {
		t.Fatalf("其他租户不应更新学校部署: %v", err)
	}
	if _, err := runtimeStore.UpdateDeploymentState(tenantCtx, tenantID, demoDeployment, disabled); err != nil {
		t.Fatal(err)
	}
	if err := preflight(tenantCtx, tenantID, value, requested, wrapper); !errors.Is(err, modelgovernance.ErrModelNotApproved) {
		t.Fatalf("审批仍有效时也不能使用停用部署: %v", err)
	}
}

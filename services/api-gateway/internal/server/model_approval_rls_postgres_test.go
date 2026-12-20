package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"edugrade-enterprise/services/api-gateway/internal/subjective"
)

func TestModelApprovalTenantRLSWithPostgresTestDatabase(t *testing.T) {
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
	cipher, err := modelgovernance.NewCredentialCipher("model-approval-rls-e2e-key-at-least-32-characters")
	if err != nil {
		t.Fatal(err)
	}
	models := modelgovernance.NewPostgresStore(admin, cipher)
	addModel := func(name string) string {
		t.Helper()
		item, err := models.CreateManagedAPIConfig(ctx, tenantID, "", modelgovernance.ManagedAPIConfigInput{
			ProviderKey: "custom", DisplayName: name, AdapterType: "openai_compatible",
			BaseURL: "https://example.invalid/v1", ModelName: name, ModelVersion: "v1", Region: "global",
			Status: "active", APIKey: "synthetic-model-approval-key",
			InitialProbe: &modelgovernance.ManagedAPIProbeResult{
				OK: true, ProbeMode: "structured", GeneratedRequest: true,
				TextCheck: modelgovernance.ManagedAPICheckResult{OK: true}, CapabilityCheck: modelgovernance.ManagedAPICheckResult{OK: true},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	first := addModel("synthetic-approval-a")
	second := addModel("synthetic-approval-b")

	const reason = "复核模型审批证据"
	const approvals = "/api/v1/model-approvals"
	run := stageModelApprovalEvaluation(t, ctx, models, tenantID, "synthetic-approval-run", "text",
		"prompt-v1", "rubric-v1", modelgovernance.EvaluationCandidateInput{ModelConfigID: first},
		modelgovernance.EvaluationCandidateInput{ModelConfigID: second})
	scope := "?tenant_id=" + tenantID
	create := func(configID, decision string) map[string]any {
		t.Helper()
		input := modelgovernance.ModelApprovalInput{
			TenantID: tenantID, EvaluationRunID: run.ID, ModelConfigID: configID, ManualReviewRate: 0.1,
			DecisionReference: decision, ExpiresAt: time.Now().UTC().Add(time.Hour), Reason: reason,
		}
		return e2ePostJSON(t, router, http.MethodPost, approvals, platform, story056JSON(t, input), http.StatusCreated)["model_approval"].(map[string]any)
	}
	primary := create(first, "synthetic-primary-decision")
	dependent := create(second, "synthetic-dependent-decision")
	duplicate := modelgovernance.ModelApprovalInput{
		TenantID: tenantID, EvaluationRunID: run.ID, ModelConfigID: first, ManualReviewRate: 0.1,
		DecisionReference: "synthetic-duplicate-decision", ExpiresAt: time.Now().UTC().Add(time.Hour), Reason: reason,
	}
	e2eExpectStatus(t, router, http.MethodPost, approvals, platform, story056JSON(t, duplicate), http.StatusConflict)
	primaryID := e2eString(t, primary, "id")
	dependentID := e2eString(t, dependent, "id")
	list := func(token, suffix string, want int) []any {
		t.Helper()
		items := e2eGetJSON(t, router, approvals+suffix, token, http.StatusOK)["model_approvals"].([]any)
		if len(items) != want {
			t.Fatalf("作用域 %q 内应有 %d 条模型审批，实际为 %#v", suffix, want, items)
		}
		return items
	}
	e2eExpectStatus(t, router, http.MethodGet, approvals+"?tenant_id="+auth.PlatformTenantID, demo, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodGet, approvals+scope, worker, "", http.StatusForbidden)
	list(platform, scope, 2)
	list(demo, "", 2)
	list(platform, "", 0)

	deletePath := "/api/v1/platform/model-api-configs/" + first + scope
	blocked := e2eExpectStatus(t, router, http.MethodDelete, deletePath, platform, "", http.StatusConflict)
	if blocked.Header().Get(httpx.ErrorCodeHeader) != "managed_model_in_use" {
		t.Fatalf("有效模型审批应阻止删除托管配置: %s", blocked.Body)
	}
	// 比较同一审批在未授权目标、过期版本及正确目标上的结果，再确认源评估作废能撤销另一条审批。
	revokePath := approvals + "/" + primaryID + "/revoke"
	revoke := modelgovernance.ModelApprovalRevokeInput{Reason: reason, ExpectedRevision: int64(primary["revision"].(float64))}
	e2eExpectStatus(t, router, http.MethodPost, revokePath, platform, story056JSON(t, revoke), http.StatusNotFound)
	// PostgreSQL 原生类型接受带花括号的值。公开入口仍沿用旧文本查询的匹配范围。
	e2eExpectStatus(t, router, http.MethodPost, approvals+"/%7B"+primaryID+"%7D/revoke"+scope, platform,
		story056JSON(t, revoke), http.StatusNotFound)
	stale := revoke
	stale.ExpectedRevision++
	e2eExpectStatus(t, router, http.MethodPost, revokePath+scope, platform, story056JSON(t, stale), http.StatusConflict)
	e2eExpectStatus(t, router, http.MethodPost, revokePath+scope, platform, story056JSON(t, revoke), http.StatusOK)
	e2eExpectStatus(t, router, http.MethodDelete, deletePath, platform, "", http.StatusNoContent)
	e2eExpectStatus(t, router, http.MethodPost, "/api/v1/model-evaluation-runs/"+run.ID+"/invalidate"+scope, platform,
		story056JSON(t, modelgovernance.EvaluationTransitionInput{Reason: reason}), http.StatusOK)
	var revoked, platformActor bool
	if err := admin.QueryRowContext(ctx, `
SELECT a.revoked_by IS NULL AND a.revoked_at IS NOT NULL AND a.revocation_reason='evaluation_invalidated: '||$3,
       EXISTS (SELECT FROM audit_log l JOIN app_user u ON u.id=l.actor_id AND u.tenant_id=l.tenant_id
        WHERE l.target_id=$2 AND l.tenant_id=$4 AND l.action='model.approval_revoked' AND u.username='platform_admin')
FROM model_approval a WHERE a.id=$1`, dependentID, primaryID, reason, auth.PlatformTenantID).Scan(&revoked, &platformActor); err != nil ||
		!revoked || !platformActor {
		t.Fatalf("评估作废撤销或代管审计不正确: revoked=%v platformActor=%v err=%v", revoked, platformActor, err)
	}

	t.Run("reference image approval uses task tenant", func(t *testing.T) {
		testReferenceImageModelApprovalRLS(t, models, modelgovernance.NewPostgresStore(runtime), tenantID)
	})
}

func stageModelApprovalEvaluation(t *testing.T, ctx context.Context, store *modelgovernance.PostgresStore, tenant, key, modality, prompt, rubric string, candidates ...modelgovernance.EvaluationCandidateInput) modelgovernance.EvaluationRun {
	t.Helper()
	const reason = "Prepare synthetic approval evidence"
	run, err := store.CreateEvaluationRun(ctx, tenant, "", modelgovernance.EvaluationRunInput{
		Key: key, DisplayName: key, DatasetReference: "synthetic-frozen-set",
		DatasetSHA256: strings.Repeat("a", 64), AuthorizationRef: "synthetic-authorization",
		EvidenceClass: modelgovernance.EvaluationEvidenceAuthorizedFrozenSet,
		Subject:       "mathematics", Grade: "senior", QuestionType: "short_answer", Modality: modality,
		SampleCount: 10, RepeatCount: 1, Reason: reason,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range candidates {
		candidate.PromptVersion, candidate.RubricVersion = prompt, rubric
		candidate.EvaluatedSamples, candidate.TeacherReviewedSamples, candidate.TeacherAcceptedSamples = 10, 10, 9
		candidate.EvidenceValidSamples, candidate.Reason = 10, reason
		if _, err := store.AddEvaluationCandidate(ctx, tenant, "", run.ID, candidate); err != nil {
			t.Fatal(err)
		}
	}
	completed, err := store.CompleteEvaluationRun(ctx, tenant, "", run.ID, reason)
	if err != nil {
		t.Fatal(err)
	}
	return completed
}

func testReferenceImageModelApprovalRLS(t *testing.T, admin, runtime *modelgovernance.PostgresStore, tenantID string) {
	t.Helper()
	ctx := t.Context()
	cfg, _, value, requested, wrapper := referenceAdmissionFixture()
	cfg.AIService.ProviderKey = "synthetic-approval-local"
	provider, err := admin.CreateProvider(ctx, tenantID, "", modelgovernance.ProviderInput{
		Key: cfg.AIService.ProviderKey, DisplayName: "Synthetic local model",
		Kind: modelgovernance.ProviderLocal, AdapterType: cfg.AIService.AdapterType, Region: cfg.AIService.DeploymentRegion,
		DataPolicy: modelgovernance.DataPolicy{RetentionMode: "no_store"}, Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	addDeployment := func(key string) string {
		t.Helper()
		deployment, err := admin.CreateDeployment(ctx, tenantID, "", modelgovernance.DeploymentInput{
			ProviderID: provider.ID, Key: key, ModelName: key, ModelVersion: requested.ModelVersion,
			Region: cfg.AIService.DeploymentRegion, CapabilityProfile: cfg.AIService.CapabilityProfile,
			Modalities: []string{"image"}, CapabilityPolicy: map[string]any{"math_wrapper_hash": wrapper},
			PricingPolicy: map[string]any{"meter": "not_configured"}, Status: "shadow_only", HealthState: "available",
		})
		if err != nil {
			t.Fatal(err)
		}
		return deployment.ID
	}
	actual := addDeployment(cfg.AIService.DeploymentKey)
	comparison := addDeployment(cfg.AIService.DeploymentKey + "-comparison")
	completed := stageModelApprovalEvaluation(t, ctx, admin, tenantID, "synthetic-image-approval-run", "image",
		requested.PromptVersion, value.Rubric.Version, modelgovernance.EvaluationCandidateInput{DeploymentID: actual},
		modelgovernance.EvaluationCandidateInput{DeploymentID: comparison})
	approved, err := admin.CreateModelApproval(ctx, tenantID, "", modelgovernance.ModelApprovalInput{
		EvaluationRunID: completed.ID, DeploymentID: actual, ManualReviewRate: 0.1,
		DecisionReference: "synthetic-image-decision", ExpiresAt: time.Now().UTC().Add(time.Hour), Reason: "Synthetic image approval",
	})
	if err != nil {
		t.Fatal(err)
	}
	runs := &referenceAdmissionRuns{value: value, run: subjective.GradingRun{AnswerSegmentID: value.SegmentID,
		ModelVersion: requested.ModelVersion, PromptVersion: requested.PromptVersion, RubricVersion: value.Rubric.Version}}
	consume := referenceImageAdmission(cfg, runtime, runs)
	// 材料消费入口在核对签名后绑定许可租户。这里用受限连接验证实际审批读取，且不发送图片。
	if err := consume(db.WithTenant(ctx, tenantID), tenantID, "synthetic-run", wrapper); err != nil {
		t.Fatalf("任务租户内的有效图像审批不可读: %v", err)
	}
	if err := consume(db.WithTenant(ctx, auth.PlatformTenantID), tenantID, "synthetic-run", wrapper); !errors.Is(err, modelgovernance.ErrModelNotApproved) {
		t.Fatalf("其他租户不应读取任务的图像审批: %v", err)
	}
	if _, err := admin.RevokeModelApproval(ctx, tenantID, "", approved.ID,
		modelgovernance.ModelApprovalRevokeInput{Reason: "Synthetic image revocation", ExpectedRevision: approved.Revision}); err != nil {
		t.Fatal(err)
	}
	if err := consume(db.WithTenant(ctx, tenantID), tenantID, "synthetic-run", wrapper); !errors.Is(err, modelgovernance.ErrModelNotApproved) {
		t.Fatalf("材料消费不应沿用之前已撤销的图像审批: %v", err)
	}
}

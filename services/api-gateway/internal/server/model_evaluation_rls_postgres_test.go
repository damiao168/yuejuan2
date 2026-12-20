package server

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
)

func TestModelEvaluationTenantRLSWithPostgresTestDatabase(t *testing.T) {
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
	cipher, err := modelgovernance.NewCredentialCipher("offline-evaluation-rls-e2e-key-at-least-32-characters")
	if err != nil {
		t.Fatal(err)
	}
	models := modelgovernance.NewPostgresStore(admin, cipher)
	addModel := func(tenant, name string) string {
		t.Helper()
		item, err := models.CreateManagedAPIConfig(ctx, tenant, "", modelgovernance.ManagedAPIConfigInput{
			ProviderKey: "custom", DisplayName: name, AdapterType: "openai_compatible",
			BaseURL: "https://example.invalid/v1", ModelName: name, ModelVersion: "v1", Region: "global",
			Status: "active", APIKey: "synthetic-evaluation-rls-key",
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
	first := addModel(tenantID, "synthetic-a")
	second := addModel(tenantID, "synthetic-b")
	outside := addModel(auth.PlatformTenantID, "synthetic-outside")

	const base = "/api/v1/model-evaluation-runs"
	const reason = "复核离线评估合成证据"
	input := modelgovernance.EvaluationRunInput{
		Key: "shared-rls-run", DisplayName: "Synthetic evaluation", DatasetReference: "frozen-set",
		DatasetSHA256: strings.Repeat("a", 64), AuthorizationRef: "approved-data",
		EvidenceClass: modelgovernance.EvaluationEvidenceAuthorizedFrozenSet,
		Subject:       "Math", Grade: "Grade 9", QuestionType: "essay", Modality: "text",
		SampleCount: 10, RepeatCount: 1, Reason: reason,
	}
	local := e2ePostJSON(t, router, http.MethodPost, base, platform, story056JSON(t, input), http.StatusCreated)["evaluation_run"].(map[string]any)
	input.TenantID = tenantID
	delegated := e2ePostJSON(t, router, http.MethodPost, base, platform, story056JSON(t, input), http.StatusCreated)["evaluation_run"].(map[string]any)
	runID := e2eString(t, delegated, "id")
	path, scope := base+"/"+runID, "?tenant_id="+tenantID
	transition := story056JSON(t, modelgovernance.EvaluationTransitionInput{Reason: reason})
	e2eExpectStatus(t, router, http.MethodGet, base+"?tenant_id="+auth.PlatformTenantID, demo, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodGet, base+scope, worker, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodPost, path+"/invalidate"+scope, worker, transition, http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodPost, path+"/complete", platform, transition, http.StatusNotFound)

	candidate := modelgovernance.EvaluationCandidateInput{
		ModelConfigID: outside, PromptVersion: "prompt-v1", RubricVersion: "rubric-v1",
		EvaluatedSamples: 10, TeacherReviewedSamples: 10, TeacherAcceptedSamples: 9,
		EvidenceValidSamples: 10, P95LatencyMS: 100, TotalCostMicros: 200, Reason: reason,
	}
	e2eExpectStatus(t, router, http.MethodPost, path+"/candidates"+scope, platform, story056JSON(t, candidate), http.StatusNotFound)
	for _, model := range []string{first, second} {
		candidate.ModelConfigID = model
		e2eExpectStatus(t, router, http.MethodPost, path+"/candidates"+scope, platform, story056JSON(t, candidate), http.StatusCreated)
	}
	completed := e2ePostJSON(t, router, http.MethodPost, path+"/complete"+scope, platform, transition, http.StatusOK)["evaluation_run"].(map[string]any)
	if completed["status"] != "completed" || len(completed["candidates"].([]any)) != 2 {
		t.Fatalf("评估完成后未读回两个候选: %#v", completed)
	}
	for _, check := range []struct{ token, url, id string }{
		{platform, base + scope, runID},
		{demo, base, runID},
		{platform, base, e2eString(t, local, "id")},
	} {
		runs := e2eGetJSON(t, router, check.url, check.token, http.StatusOK)["evaluation_runs"].([]any)
		if len(runs) != 1 || runs[0].(map[string]any)["id"] != check.id {
			t.Fatalf("评估列表返回了其他租户的数据: %#v", runs)
		}
	}

	// 审批触发器也要读目标学校的来源，随后作废来源必须在同一事务撤销审批。
	approval := e2ePostJSON(t, router, http.MethodPost, "/api/v1/model-approvals", platform,
		story056JSON(t, modelgovernance.ModelApprovalInput{
			TenantID: tenantID, EvaluationRunID: runID, ModelConfigID: first, ManualReviewRate: 0.1,
			DecisionReference: "evaluation-rls-decision", ExpiresAt: time.Now().UTC().Add(time.Hour), Reason: reason,
		}), http.StatusCreated)["model_approval"].(map[string]any)
	approvalID := e2eString(t, approval, "id")
	e2eExpectStatus(t, router, http.MethodPost, path+"/invalidate"+scope, platform, transition, http.StatusOK)
	var delegatedAttribution, platformAudit bool
	if err := admin.QueryRowContext(ctx, `
SELECT r.created_by IS NULL AND r.completed_by IS NULL AND r.invalidated_by IS NULL
       AND a.created_by IS NULL AND a.revoked_by IS NULL AND a.revoked_at IS NOT NULL
       AND NOT EXISTS (SELECT FROM model_evaluation_candidate c WHERE c.run_id=r.id AND c.created_by IS NOT NULL),
       EXISTS (
         SELECT FROM audit_log l JOIN app_user u ON u.tenant_id=l.tenant_id AND u.id=l.actor_id
         WHERE l.tenant_id=$3 AND u.username='platform_admin' AND l.target_id=r.id
           AND l.action='model.evaluation_invalidated' AND l.after_value->>'tenant_id'=r.tenant_id::text
       )
FROM model_evaluation_run r JOIN model_approval a ON a.tenant_id=r.tenant_id AND a.evaluation_run_id=r.id
WHERE r.id=$1 AND a.id=$2`, runID, approvalID, auth.PlatformTenantID).Scan(&delegatedAttribution, &platformAudit); err != nil ||
		!delegatedAttribution || !platformAudit {
		t.Fatalf("代管不能写入跨租户 actor，审计必须保留平台操作者: attribution=%v audit=%v err=%v", delegatedAttribution, platformAudit, err)
	}
}

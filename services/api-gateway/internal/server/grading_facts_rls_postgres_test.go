package server

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/gradingevaluation"
)

func TestGradingEvaluationRunTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	token := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)

	const base = "/api/v1/grading-evaluations"
	created := e2ePostJSON(t, router, http.MethodPost, base, token, story056JSON(t, gradingevaluation.CreateRunInput{
		Key: "grading-run-rls", DisplayName: "Synthetic grading evaluation", ModelReference: "synthetic-cloud", PromptVersion: "p1",
		RubricVersion: "r1", DatasetReference: "synthetic-dataset", DatasetSHA256: strings.Repeat("a", 64),
	}), http.StatusCreated)["evaluation_run"].(map[string]any)
	id := e2eString(t, created, "id")
	tenant := e2eString(t, created, "tenant_id")
	observation := gradingevaluation.AddObservationInput{
		ResponseKey: "r1", ResponseFingerprint: strings.Repeat("b", 64), ReferenceKind: "gold",
		Subject: "mathematics", Archetype: "structured_steps", OCRQuality: "high", AnswerLength: "medium",
		RubricComplexity: "medium", ReferenceScore: 4, ModelScore: 3, MaxScore: 4, ErrorSource: "model_scoring", ReferenceReviewers: 1,
	}
	path := base + "/" + id
	// 观察触发器和完成操作都读父运行。用受限网关核对这两个入口仍能锁住本租户的运行。
	e2ePostJSON(t, router, http.MethodPost, path+"/observations", token, story056JSON(t, observation), http.StatusCreated)
	completed := e2ePostJSON(t, router, http.MethodPost, path+"/complete", token, "", http.StatusOK)["evaluation_run"].(map[string]any)
	if completed["status"] != string(gradingevaluation.RunCompleted) || completed["observation_count"] != float64(1) {
		t.Fatalf("completion did not preserve the tenant's observation: %+v", completed)
	}
	observation.ResponseKey = "r2"
	observation.ResponseFingerprint = strings.Repeat("c", 64)
	e2eExpectStatus(t, router, http.MethodPost, path+"/observations", token, story056JSON(t, observation), http.StatusConflict)

	for _, scope := range []string{tenant, auth.PlatformTenantID, "", tenant} {
		var got, want int
		if scope == tenant {
			want = 1
		}
		if err := runtime.QueryRowContext(db.WithTenant(t.Context(), scope), `SELECT count(*) FROM grading_evaluation_run
WHERE id=$1 AND status='completed'`, id).Scan(&got); err != nil || got != want {
			t.Fatalf("scope %q completed runs=%d, want %d: %v", scope, got, want, err)
		}
	}
}

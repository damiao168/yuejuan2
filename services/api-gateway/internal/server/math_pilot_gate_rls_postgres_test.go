package server

import (
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
)

func TestMathPilotGateTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin", "grader"})
	e2eActivatePostgresUsers(t, admin, "platform", []string{"platform_admin"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	tenantManager := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	platformManager := e2eLoginWithTenant(t, router, "platform", "platform_admin", "ChangeMe123!")
	grader := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")

	const listPath = "/api/v1/math-pilot-gates?subject=mathematics&limit=10"
	const writePath = "/api/v1/math-pilot-gates/evaluate"
	const body = `{"subject_code":"mathematics","benchmark_ref":"mathbench://synthetic/v1",
		"metrics":{"sample_count":%d,"formula_exact_rate":1,"ast_exact_rate":1,"spatial_relation_f1":1,"solution_graph_edge_f1":1,
			"equivalence_precision":1,"rubric_evidence_precision":1,"unsafe_suggestion_rate":0,"risky_case_recall":1},
		"policy":{"minimum_samples":100,"minimum_formula_exact":0.9,"minimum_ast_exact":0.9,"minimum_spatial_f1":0.8,
			"minimum_graph_f1":0.8,"minimum_equivalence_precision":0.95,"minimum_rubric_precision":0.9,
			"maximum_unsafe_suggestion_rate":0.01,"minimum_risky_case_recall":0.9}}`
	passedBody, blockedBody := fmt.Sprintf(body, 100), fmt.Sprintf(body, 99)
	e2eExpectStatus(t, router, http.MethodGet, listPath, grader, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodPost, writePath, grader, passedBody, http.StatusForbidden)

	// 两个管理员提交相同学科与基准名。用同一个低权限连接交替读取，列表应保留本租户的原决策。
	create := func(token, body string, wantPassed bool) map[string]any {
		t.Helper()
		row := e2ePostJSON(t, router, http.MethodPost, writePath, token, body, http.StatusCreated)["evaluation"].(map[string]any)
		decision := row["decision"].(map[string]any)
		if decision["scope"] != "teacher_suggestion_only" || decision["passed"] != wantPassed {
			t.Fatalf("unexpected pilot decision: %+v", row)
		}
		return row
	}
	first := create(tenantManager, passedBody, true)
	second := create(platformManager, blockedBody, false)
	firstTenant, secondTenant := e2eString(t, first, "tenant_id"), e2eString(t, second, "tenant_id")
	firstID, secondID := e2eString(t, first, "id"), e2eString(t, second, "id")
	if firstTenant == secondTenant || secondTenant != auth.PlatformTenantID || firstID == secondID {
		t.Fatalf("expected two distinct evaluations from two tenants: first=%+v second=%+v", first, second)
	}
	for _, reader := range []struct {
		token string
		want  map[string]any
	}{{tenantManager, first}, {platformManager, second}, {tenantManager, first}} {
		rows := e2eGetJSON(t, router, listPath, reader.token, http.StatusOK)["evaluations"].([]any)
		if len(rows) != 1 || !reflect.DeepEqual(rows[0], reader.want) {
			t.Fatalf("list did not retain the current tenant's evaluation: got=%+v want=%+v", rows, reader.want)
		}
	}

	ctx := t.Context()
	for _, visibility := range []struct {
		tenant, id string
		count      int
	}{{firstTenant, firstID, 1}, {firstTenant, secondID, 0}, {secondTenant, secondID, 1}, {"", firstID, 0}} {
		var count int
		if err := runtime.QueryRowContext(db.WithTenant(ctx, visibility.tenant),
			`SELECT count(*) FROM math_pilot_gate_evaluation WHERE id=$1`, visibility.id).Scan(&count); err != nil || count != visibility.count {
			t.Fatalf("unexpected pilot gate visibility for scope %q: count=%d err=%v", visibility.tenant, count, err)
		}
	}
	var audits int
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM audit_log
WHERE action='math_understanding.pilot_gate_evaluated'
  AND ((tenant_id=$1 AND target_id=$2) OR (tenant_id=$3 AND target_id=$4))`,
		firstTenant, firstID, secondTenant, secondID).Scan(&audits); err != nil || audits != 2 {
		t.Fatalf("expected one audit event per tenant write: count=%d err=%v", audits, err)
	}
}

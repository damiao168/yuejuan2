package modelgovernance

import (
	"database/sql/driver"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

func TestPostgresLocalBaselineDistinguishesEmptyAndInvalidTenant(t *testing.T) {
	baseline := testBaseline()
	for _, tc := range []struct {
		name, tenant string
		boundTenant  any
	}{
		{name: "explicit maintenance scope"},
		{name: "one canonical tenant", tenant: sqlTenant, boundTenant: sqlTenant},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, script := openGovernanceSQL(t, nil,
				governanceSQLStep{kind: "begin"},
				governanceSQLStep{kind: "exec", fragment: "($1::uuid IS NULL OR tenant.id = $1::uuid)",
					args: []any{tc.boundTenant, baseline.ProviderKey, baseline.ProviderName, baseline.AdapterType, baseline.Region}},
				governanceSQLStep{kind: "exec", fragment: "($1::uuid IS NULL OR provider.tenant_id = $1::uuid)",
					args: []any{tc.boundTenant, baseline.DeploymentKey, baseline.ModelName, baseline.ModelVersion,
						baseline.Region, baseline.CapabilityProfile, baseline.ProviderKey}},
				governanceSQLStep{kind: "commit"},
			)
			if err := store.EnsureLocalBaseline(t.Context(), tc.tenant, baseline); err != nil {
				t.Fatal(err)
			}
			script.requireDone(t)
		})
	}
	store, script := openGovernanceSQL(t, nil)
	for _, tenant := range []string{strings.ToUpper(sqlTenant), "{" + sqlTenant + "}", " ", "not-a-uuid"} {
		if err := store.EnsureLocalBaseline(t.Context(), tenant, baseline); err != nil {
			t.Fatalf("unmatched tenant %q returned %v", tenant, err)
		}
	}
	script.requireDone(t)
}

func TestPostgresGovernedMutationsRejectNonCanonicalUUIDs(t *testing.T) {
	ctx := t.Context()
	store, script := openGovernanceSQL(t, nil)
	for _, id := range []string{strings.ToUpper(sqlDefault), "{" + sqlDefault + "}", "not-a-uuid"} {
		if _, err := store.UpdateProviderStatus(ctx, sqlTenant, id, ProviderStatusInput{Status: "disabled"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("update provider %q: %v", id, err)
		}
		if _, err := store.CreateDeployment(ctx, sqlTenant, sqlActor, DeploymentInput{ProviderID: id}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("create deployment for provider %q: %v", id, err)
		}
		if _, err := store.UpdateDeploymentState(ctx, sqlTenant, id, DeploymentStateInput{Status: "disabled"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("update deployment %q: %v", id, err)
		}
		for _, input := range []SandboxApprovalInput{
			validSandboxApprovalInput(id, sqlOther, time.Now().UTC()),
			validSandboxApprovalInput(sqlOther, id, time.Now().UTC()),
		} {
			if _, err := store.CreateSandboxApproval(ctx, sqlTenant, sqlActor, input); !errors.Is(err, ErrNotFound) {
				t.Fatalf("create approval for inventory %q: %v", id, err)
			}
		}
		if _, err := store.RevokeSandboxApproval(ctx, sqlTenant, sqlActor, id, "close sandbox"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("revoke sandbox approval %q: %v", id, err)
		}
		if _, err := store.AddEvaluationCandidate(ctx, sqlTenant, sqlActor, id, EvaluationCandidateInput{}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("add candidate to run %q: %v", id, err)
		}
		if _, err := store.CompleteEvaluationRun(ctx, sqlTenant, sqlActor, id, "complete run"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("complete run %q: %v", id, err)
		}
		if _, err := store.InvalidateEvaluationRun(ctx, sqlTenant, sqlActor, id, "withdraw run"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("invalidate run %q: %v", id, err)
		}
		if _, err := store.ListEvaluationRuns(ctx, sqlTenant, EvaluationListFilter{CursorID: id}); !errors.Is(err, pagination.ErrInvalidCursor) {
			t.Fatalf("use cursor %q: %v", id, err)
		}
	}
	script.requireDone(t)
}

func TestPostgresManagedEvaluationCandidateRequiresCanonicalConfigID(t *testing.T) {
	run := EvaluationRun{ID: sqlDefault, SampleCount: 10, RepeatCount: 2}
	draft := governanceSQLStep{
		kind: "query", fragment: "WHERE tenant_id = $1 AND id = $2::uuid",
		args: []any{sqlTenant, run.ID}, columns: 18,
		rows: [][]driver.Value{{
			run.ID, sqlTenant, "fixture-run", "Synthetic run", "fixture", strings.Repeat("a", 64), "",
			EvaluationEvidenceProtocolFixture, "math", "grade", "short_answer", "text",
			int64(run.SampleCount), int64(run.RepeatCount), EvaluationStatusDraft, nil, nil, governanceSQLTime(),
		}},
	}
	store, script := openGovernanceSQL(t, nil, draft)
	input := validEvaluationCandidateInput("", run)
	input.ModelConfigID = strings.ToUpper(sqlOther)
	if _, err := store.AddEvaluationCandidate(t.Context(), sqlTenant, sqlActor, run.ID, input); !errors.Is(err, ErrNotFound) {
		t.Fatalf("managed model alias returned %v", err)
	}
	script.requireDone(t)
}

func TestEvaluationListHandlerRejectsNonCanonicalUUIDCursor(t *testing.T) {
	handler := NewHandler(NewMemoryStore(), nil, nil)
	user := auth.User{ID: sqlActor, TenantID: sqlTenant, Permissions: []string{"model:read"}}
	cursor := pagination.Encode(governanceSQLTime(), strings.ToUpper(sqlDefault))
	response := performHandlerRequest(t, user, http.MethodGet, "/api/v1/model-evaluation-runs?cursor="+cursor, "", handler.ListEvaluationRuns)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "invalid_pagination") {
		t.Fatalf("non-canonical cursor returned %d: %s", response.Code, response.Body.String())
	}
}

func TestPostgresModelApprovalRevokeUsesCanonicalTenantBoundLookup(t *testing.T) {
	input := ModelApprovalRevokeInput{ExpectedRevision: 1, Reason: "withdraw approval"}
	for _, id := range []string{strings.ToUpper(sqlDefault), "{" + sqlDefault + "}", "not-a-uuid"} {
		store, script := openGovernanceSQL(t, nil)
		if _, err := store.RevokeModelApproval(t.Context(), sqlTenant, sqlOther, id, input); !errors.Is(err, ErrNotFound) {
			t.Fatalf("non-canonical approval %q should not resolve: %v", id, err)
		}
		script.requireDone(t)
	}

	t.Run("canonical ID still observes the revision", func(t *testing.T) {
		store, script := openGovernanceSQL(t, nil,
			governanceSQLStep{kind: "query", fragment: "WHERE tenant_id = $1\n  AND id = $2::uuid",
				args: []any{sqlTenant, sqlDefault, sqlOther, input.Reason, input.ExpectedRevision}, columns: 26},
			governanceSQLStep{kind: "query", fragment: "WHERE tenant_id = $1 AND id = $2::uuid",
				args: []any{sqlTenant, sqlDefault}, columns: 2, rows: [][]driver.Value{{int64(2), nil}}},
		)
		if _, err := store.RevokeModelApproval(t.Context(), sqlTenant, sqlOther, sqlDefault, input); !errors.Is(err, ErrRevisionConflict) {
			t.Fatalf("stale revoke error = %v, want revision conflict", err)
		}
		script.requireDone(t)
	})
}

func TestPostgresTenantPolicyPreservesCanonicalModelReferenceAndRollback(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		stale    bool
		want     error
	}{
		{name: "canonical config", id: sqlOther},
		{name: "non-canonical config rolls back replacement", id: strings.ToUpper(sqlOther), want: ErrInvalidPolicy},
		{name: "stale version takes precedence", id: strings.ToUpper(sqlOther), stale: true, want: ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := PolicyUpdateInput{
				Mode: ModeCloudSuggestion, ExternalEnabled: true, TextExportEnabled: true,
				ExpectedVersion: 1, FallbackMode: "manual_only", Reason: "update allowlist",
				AllowedModelConfigIDs: []string{tc.id},
			}
			update := governanceSQLStep{kind: "query", fragment: "AND version = $11", columns: 15}
			if !tc.stale {
				update.rows = [][]driver.Value{{
					sqlDefault, sqlTenant, "default", "test policy", string(input.Mode), true, true, false,
					[]byte(`[]`), int64(0), int64(0), input.FallbackMode, "active", int64(2), time.Unix(0, 0),
				}}
			}
			steps := []governanceSQLStep{{kind: "begin"}, update}
			if !tc.stale {
				steps = append(steps, governanceSQLStep{
					kind: "exec", fragment: "WHERE tenant_id = $1 AND policy_id = $2::uuid",
					args: []any{sqlTenant, sqlDefault},
				})
			}
			if tc.want == nil {
				steps = append(steps, governanceSQLStep{
					kind: "exec", fragment: "WHERE config.tenant_id = $1::uuid AND config.id = $3::uuid",
					args: []any{sqlTenant, sqlDefault, sqlOther},
				}, governanceSQLStep{kind: "commit"})
			} else {
				steps = append(steps, governanceSQLStep{kind: "rollback"})
			}
			store, script := openGovernanceSQL(t, nil, steps...)
			got, err := store.UpdatePolicy(t.Context(), sqlTenant, "", input)
			if !errors.Is(err, tc.want) {
				t.Fatalf("policy update error = %v, want %v", err, tc.want)
			}
			if tc.want == nil && (got.Version != 2 || len(got.AllowedModelConfigIDs) != 1 || got.AllowedModelConfigIDs[0] != tc.id) {
				t.Fatalf("updated policy = %+v", got)
			}
			script.requireDone(t)
		})
	}
}

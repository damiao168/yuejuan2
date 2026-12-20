package modelgovernance

import (
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"
)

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

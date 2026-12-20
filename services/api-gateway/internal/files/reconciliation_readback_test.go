package files

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

func TestRetentionReportReadOnlyPagination(t *testing.T) {
	const tenant = "aaaaaaaa-0000-4000-8000-000000000001"
	const first = "bbbbbbbb-0000-4000-8000-000000000001"
	const second = "bbbbbbbb-0000-4000-8000-000000000002"
	expired := time.Unix(1, 0).UTC()
	// 多读一行只用于产生游标；下一页从最后一条已交付记录继续。
	r := newReconciliationBatch21(t, []reconciliationBatch21Step{
		{kind: "begin", args: []any{int64(sql.LevelRepeatableRead), true}},
		{kind: "query", fragment: "row_security_active", columns: 1, rows: [][]driver.Value{{true}}},
		{kind: "query", fragment: "alias.storage_bucket=asset.storage_bucket", columns: 3, args: []any{tenant, "", int64(2)},
			rows: [][]driver.Value{{first, "generic", expired}, {second, "capture_batch", expired}}},
		{kind: "commit"},
		{kind: "begin", args: []any{int64(sql.LevelRepeatableRead), true}},
		{kind: "query", fragment: "row_security_active", columns: 1, rows: [][]driver.Value{{true}}},
		{kind: "query", fragment: "ORDER BY asset.id", columns: 3, args: []any{tenant, first, int64(2)},
			rows: [][]driver.Value{{second, "capture_batch", expired}}},
		{kind: "commit"},
	})
	store := NewPostgresStore(r.pool)
	page, err := store.ReportExpiredRetention(t.Context(), tenant, "", 1)
	want := RetentionCandidate{AssetID: first, OwnerType: "generic", RetentionUntil: expired}
	if err != nil || len(page.Candidates) != 1 || page.Candidates[0] != want || page.NextAfterID != first {
		t.Fatalf("first page=%#v err=%v", page, err)
	}
	last, err := store.ReportExpiredRetention(t.Context(), tenant, page.NextAfterID, 1)
	if err != nil || len(last.Candidates) != 1 || last.Candidates[0].AssetID != second || last.NextAfterID != "" {
		t.Fatalf("last page=%#v err=%v", last, err)
	}
}

func TestRetentionReportRejectsPartialOrUnscopedResults(t *testing.T) {
	const tenant = "aaaaaaaa-0000-4000-8000-000000000001"
	fault := errors.New("synthetic database fault")
	visible := reconciliationBatch21Step{kind: "query", fragment: "row_security_active", columns: 1, rows: [][]driver.Value{{true}}}
	row := []driver.Value{"bbbbbbbb-0000-4000-8000-000000000001", "generic", time.Unix(1, 0)}
	for _, test := range []struct {
		name    string
		steps   []reconciliationBatch21Step
		wantErr error
	}{
		{"scope", []reconciliationBatch21Step{
			{kind: "query", fragment: "row_security_active", columns: 1, rows: [][]driver.Value{{false}}}, {kind: "rollback"},
		}, nil},
		{"scope read failure", []reconciliationBatch21Step{
			{kind: "query", fragment: "row_security_active", err: fault}, {kind: "rollback"},
		}, fault},
		{"candidate read failure", []reconciliationBatch21Step{
			visible, {kind: "query", fragment: "ORDER BY asset.id", err: fault}, {kind: "rollback"},
		}, fault},
		{"candidate iteration failure", []reconciliationBatch21Step{
			visible, {kind: "query", fragment: "ORDER BY asset.id", columns: 3, rows: [][]driver.Value{row}, iterationErr: fault}, {kind: "rollback"},
		}, fault},
		{"commit failure", []reconciliationBatch21Step{
			visible, {kind: "query", fragment: "ORDER BY asset.id", columns: 3, rows: [][]driver.Value{row}}, {kind: "commit", err: fault},
		}, fault},
	} {
		t.Run(test.name, func(t *testing.T) {
			steps := append([]reconciliationBatch21Step{{kind: "begin", args: []any{int64(sql.LevelRepeatableRead), true}}}, test.steps...)
			page, err := NewPostgresStore(newReconciliationBatch21(t, steps).pool).ReportExpiredRetention(t.Context(), tenant, "", 1)
			if err == nil || (test.wantErr != nil && !errors.Is(err, test.wantErr)) || page.Candidates != nil || page.NextAfterID != "" {
				t.Fatalf("failed read exposed a partial page %#v, err=%v", page, err)
			}
			if test.wantErr == nil && err.Error() != "retention report requires the database maintenance scope" {
				t.Fatalf("unexpected scope error: %v", err)
			}
		})
	}
	for _, invalid := range []struct {
		tenant string
		cursor string
		limit  int
	}{
		{tenant: "bad", limit: 1}, {tenant: tenant, cursor: "bad", limit: 1}, {tenant: tenant, limit: 0}, {tenant: tenant, limit: 1001},
	} {
		store := NewPostgresStore(newReconciliationBatch21(t, nil).pool)
		page, err := store.ReportExpiredRetention(t.Context(), invalid.tenant, invalid.cursor, invalid.limit)
		if err == nil || page.Candidates != nil || page.NextAfterID != "" {
			t.Fatalf("invalid input %#v was not rejected: page=%#v err=%v", invalid, page, err)
		}
	}
}

func TestMaintenanceReconciliationUsesOneReadOnlySnapshot(t *testing.T) {
	started := time.Unix(1, 0).UTC()
	finished := time.Unix(2, 0).UTC()
	ctx := db.WithTenant(t.Context(), "current-user-tenant")
	if NewMaintenanceReconciliationReader(nil) != nil {
		t.Fatal("absent maintenance pool registered a reader")
	}
	start := reconciliationBatch21Step{kind: "begin", args: []any{int64(sql.LevelRepeatableRead), true}, check: func(c context.Context) {
		if _, bound := db.TenantFromContext(c); bound {
			t.Error("maintenance snapshot retained the requesting user's tenant")
		}
	}}
	runRow := reconciliationBatch21Step{kind: "query", fragment: "FROM file_reconciliation_run", columns: 10, rows: [][]driver.Value{
		{"run", "report", "completed", int64(3), int64(1), int64(1), int64(0), started, finished, ""},
	}}
	finding := reconciliationBatch21Step{kind: "query", fragment: "FROM file_reconciliation_finding", args: []any{"run"}, columns: 10,
		rows: [][]driver.Value{{"finding", "run", "", "", "bucket", "tenant/orphan", "orphan_object", []byte(`{"size_bytes":10}`), false, finished}}}
	t.Run("run and findings", func(t *testing.T) {
		pool := newReconciliationBatch21(t, []reconciliationBatch21Step{start, runRow, finding, {kind: "commit"}}).pool
		run, findings, err := NewMaintenanceReconciliationReader(pool).LatestReconciliation(ctx)
		if err != nil || run.ID != "run" || run.CompletedAt == nil || !run.CompletedAt.Equal(finished) || len(findings) != 1 {
			t.Fatalf("snapshot run=%#v findings=%#v err=%v", run, findings, err)
		}
		if got := findings[0]; got.RunID != run.ID || got.TenantID != "" || got.FileAssetID != "" || got.Detail["size_bytes"] != float64(10) {
			t.Fatalf("orphan finding lost its evidence: %#v", got)
		}
	})
	t.Run("before first run", func(t *testing.T) {
		empty := reconciliationBatch21Step{kind: "query", fragment: "FROM file_reconciliation_run", columns: 10}
		pool := newReconciliationBatch21(t, []reconciliationBatch21Step{start, empty, {kind: "commit"}}).pool
		run, findings, err := NewMaintenanceReconciliationReader(pool).LatestReconciliation(ctx)
		if err != nil || run.ID != "" || findings == nil || len(findings) != 0 {
			t.Fatalf("empty snapshot run=%#v findings=%#v err=%v", run, findings, err)
		}
	})
	t.Run("finding read error", func(t *testing.T) {
		fault := errors.New("findings unavailable")
		broken := finding
		broken.iterationErr = fault
		pool := newReconciliationBatch21(t, []reconciliationBatch21Step{start, runRow, broken, {kind: "rollback"}}).pool
		run, findings, err := NewMaintenanceReconciliationReader(pool).LatestReconciliation(ctx)
		if !errors.Is(err, fault) || run.ID != "run" || findings != nil {
			t.Fatalf("partial snapshot leaked run=%#v findings=%#v err=%v", run, findings, err)
		}
	})
	t.Run("historical array must not become an empty finding", func(t *testing.T) {
		invalid := finding
		invalid.rows = [][]driver.Value{append([]driver.Value(nil), finding.rows[0]...)}
		invalid.rows[0][7] = []byte(`[]`)
		invalid.rows = append(finding.rows, invalid.rows...)
		pool := newReconciliationBatch21(t, []reconciliationBatch21Step{start, runRow, invalid, {kind: "rollback"}}).pool
		run, findings, err := NewMaintenanceReconciliationReader(pool).LatestReconciliation(ctx)
		var decodeErr *json.UnmarshalTypeError
		if !errors.As(err, &decodeErr) || run.ID != "run" || findings != nil {
			t.Fatalf("malformed history exposed a partial snapshot: run=%#v findings=%#v err=%v", run, findings, err)
		}
	})
	t.Run("historical JSON null is readable", func(t *testing.T) {
		legacy := finding
		legacy.rows = [][]driver.Value{append([]driver.Value(nil), finding.rows[0]...)}
		legacy.rows[0][7] = []byte(`null`)
		pool := newReconciliationBatch21(t, []reconciliationBatch21Step{start, runRow, legacy, {kind: "commit"}}).pool
		_, findings, err := NewMaintenanceReconciliationReader(pool).LatestReconciliation(ctx)
		if err != nil || len(findings) != 1 || findings[0].Detail != nil {
			t.Fatalf("legacy snapshot findings=%#v err=%v", findings, err)
		}
	})
}

func TestReconciliationFindingRejectsUnencodableEvidenceBeforeWrite(t *testing.T) {
	// 模拟库没有任何预期操作。编码失败后即使尝试 INSERT 也会使测试失败。
	r := newReconciliationBatch21(t, nil)
	finding, err := r.addFinding(t.Context(), "run", FileAsset{}, reconciliationFindingInput{
		code: "hash_mismatch", detail: map[string]any{"unexpected": math.Inf(1)},
	})
	var encodeErr *json.UnsupportedValueError
	if !errors.As(err, &encodeErr) || finding.ID != "" {
		t.Fatalf("failed evidence returned finding=%#v err=%v", finding, err)
	}
}

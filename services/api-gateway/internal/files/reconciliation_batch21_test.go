package files

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

type reconciliationBatch21Step struct {
	kind, fragment string
	rows           [][]driver.Value
	columns        int
	affected       int64
	err            error
	iterationErr   error
	args           []any
	check          func(context.Context)
}

// 同一脚本记录 SQL 和对象操作，只验证调用顺序，不模拟真实数据库或对象存储并发。
type reconciliationBatch21Script struct {
	t     *testing.T
	steps []reconciliationBatch21Step
	next  int
}

func (s *reconciliationBatch21Script) take(ctx context.Context, kind, query string, args []driver.NamedValue) (reconciliationBatch21Step, error) {
	if s.next == len(s.steps) {
		s.t.Errorf("unexpected %s: %s", kind, query)
		return reconciliationBatch21Step{}, errors.New("unexpected operation")
	}
	step := s.steps[s.next]
	s.next++
	if step.kind != kind || !strings.Contains(query, step.fragment) {
		s.t.Errorf("step %d: %s %q, want %s containing %q", s.next, kind, query, step.kind, step.fragment)
		return step, errors.New("operation order mismatch")
	}
	if step.args != nil {
		values := make([]any, len(args))
		for i, arg := range args {
			values[i] = arg.Value
		}
		if !reflect.DeepEqual(values, step.args) {
			s.t.Errorf("step %d arguments: %#v, want %#v", s.next, values, step.args)
		}
	}
	if step.check != nil {
		step.check(ctx)
	}
	return step, step.err
}

type reconciliationBatch21Connector struct{ script *reconciliationBatch21Script }

func (c reconciliationBatch21Connector) Connect(context.Context) (driver.Conn, error) {
	return &reconciliationBatch21Conn{c.script}, nil
}
func (c reconciliationBatch21Connector) Driver() driver.Driver { return c }
func (reconciliationBatch21Connector) Open(string) (driver.Conn, error) {
	return nil, errors.New("use test connector")
}

type reconciliationBatch21Conn struct{ script *reconciliationBatch21Script }

func (*reconciliationBatch21Conn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare")
}
func (*reconciliationBatch21Conn) Close() error { return nil }
func (*reconciliationBatch21Conn) Begin() (driver.Tx, error) {
	return nil, errors.New("unexpected transaction")
}
func (c *reconciliationBatch21Conn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	args := []driver.NamedValue{{Value: int64(opts.Isolation)}, {Value: opts.ReadOnly}}
	if _, err := c.script.take(ctx, "begin", "", args); err != nil {
		return nil, err
	}
	return &reconciliationBatch21Tx{ctx: ctx, script: c.script}, nil
}

type reconciliationBatch21Tx struct {
	ctx    context.Context
	script *reconciliationBatch21Script
}

func (tx *reconciliationBatch21Tx) Commit() error {
	_, err := tx.script.take(tx.ctx, "commit", "", nil)
	return err
}

func (tx *reconciliationBatch21Tx) Rollback() error {
	_, err := tx.script.take(tx.ctx, "rollback", "", nil)
	return err
}

func (c *reconciliationBatch21Conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	step, err := c.script.take(ctx, "query", query, args)
	if err != nil {
		return nil, err
	}
	if step.fragment == "INSERT INTO file_reconciliation_finding" {
		step.columns = 10
		step.rows = [][]driver.Value{{"finding", args[0].Value, args[1].Value, args[2].Value, args[3].Value,
			args[4].Value, args[5].Value, args[6].Value, args[7].Value, time.Unix(1, 0)}}
	}
	return &reconciliationBatch21Rows{step: step}, nil
}
func (c *reconciliationBatch21Conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	step, err := c.script.take(ctx, "exec", query, args)
	return driver.RowsAffected(step.affected), err
}

type reconciliationBatch21Rows struct {
	step reconciliationBatch21Step
	next int
}

func (r *reconciliationBatch21Rows) Columns() []string { return make([]string, r.step.columns) }
func (*reconciliationBatch21Rows) Close() error        { return nil }
func (r *reconciliationBatch21Rows) Next(dest []driver.Value) error {
	if r.next == len(r.step.rows) {
		if r.step.iterationErr != nil {
			return r.step.iterationErr
		}
		return io.EOF
	}
	copy(dest, r.step.rows[r.next])
	r.next++
	return nil
}

type reconciliationBatch21Objects struct{ script *reconciliationBatch21Script }

func (o reconciliationBatch21Objects) Put(context.Context, string, string, io.Reader, int64, string) error {
	return errors.New("unexpected put")
}
func (o reconciliationBatch21Objects) Stat(ctx context.Context, _, _ string) (ObjectInfo, error) {
	_, err := o.script.take(ctx, "stat", "", nil)
	return ObjectInfo{SizeBytes: 1}, err
}
func (o reconciliationBatch21Objects) Get(ctx context.Context, _, _ string) (io.ReadCloser, error) {
	_, err := o.script.take(ctx, "get", "", nil)
	return &reconciliationBatch21Body{Reader: strings.NewReader("x"), script: o.script}, err
}
func (o reconciliationBatch21Objects) Remove(ctx context.Context, _, _ string) error {
	_, err := o.script.take(ctx, "remove", "", nil)
	return err
}
func (o reconciliationBatch21Objects) List(ctx context.Context, _, _ string, _ int) ([]ObjectInfo, error) {
	_, err := o.script.take(ctx, "list", "", nil)
	return []ObjectInfo{{Bucket: "bucket", Key: "tenant/orphan", SizeBytes: 1}}, err
}

type reconciliationBatch21Body struct {
	*strings.Reader
	script *reconciliationBatch21Script
}

func (b *reconciliationBatch21Body) Close() error {
	_, err := b.script.take(context.Background(), "close", "", nil)
	return err
}

func newReconciliationBatch21(t *testing.T, steps []reconciliationBatch21Step) *Reconciler {
	t.Helper()
	script := &reconciliationBatch21Script{t: t, steps: steps}
	database := sql.OpenDB(reconciliationBatch21Connector{script})
	t.Cleanup(func() {
		_ = database.Close()
		if script.next != len(steps) {
			t.Errorf("only consumed %d/%d operations", script.next, len(steps))
		}
	})
	return NewReconciler(database, reconciliationBatch21Objects{script})
}

func TestReconciliationInspectBranchOrder(t *testing.T) {
	finding := reconciliationBatch21Step{kind: "query", fragment: "INSERT INTO file_reconciliation_finding"}
	setState := reconciliationBatch21Step{kind: "exec", fragment: "SET lifecycle_status=$3", affected: 1}
	matched := func(tail ...reconciliationBatch21Step) []reconciliationBatch21Step {
		return append([]reconciliationBatch21Step{{kind: "stat"}, {kind: "get"}, {kind: "close"}}, tail...)
	}
	pinned := reconciliationBatch21Step{kind: "query", fragment: "FROM question_reference_manifest_item", columns: 1, rows: [][]driver.Value{{true}}}
	cases := []fileReconciliationBranchCase{
		{"missing callback", LifecycleActive, true, []reconciliationBatch21Step{finding, {kind: "stat", err: ErrObjectNotFound}, setState, finding}, []string{"tenant_prefix_mismatch", "object_missing"}, true, nil},
		{"verified callback", LifecyclePendingUpload, true, append([]reconciliationBatch21Step{finding}, matched(setState, finding)...), []string{"tenant_prefix_mismatch", "recoverable_pending_upload"}, true, nil},
		{"reported reference pin", LifecyclePendingDelete, false, matched(pinned, finding), []string{"reference_material_pinned"}, false, nil},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			assertFileReconciliationBranchOrder(t, test)
		})
	}
}

func TestReconciliationDefersWorkerProxyUntilTaskConfirmation(t *testing.T) {
	const tenant = "00000000-0000-0000-0000-000000000001"
	const assetID = "00000000-0000-0000-0000-000000000002"
	reconciler := newReconciliationBatch21(t, []reconciliationBatch21Step{
		{kind: "query", fragment: "INSERT INTO file_reconciliation_finding"},
	})
	asset := FileAsset{ID: assetID, TenantID: tenant, StorageKey: workerProxyStoragePrefix(tenant) + "fixture.png",
		Lifecycle: LifecyclePendingUpload, CreatedAt: time.Unix(1, 0)}
	findings, err := reconciler.inspectAsset(t.Context(), "synthetic-run", asset, ReconciliationOptions{Repair: true, StaleAfter: time.Hour})
	if err != nil || len(findings) != 1 || findings[0].Code != "worker_proxy_upload_pending" || findings[0].Repaired {
		t.Fatalf("inspection repaired an upload that needs a lease: findings=%+v, err=%v", findings, err)
	}
}

func TestReconciliationOnlyReportsLegacyAssetDeletion(t *testing.T) {
	finding := reconciliationBatch21Step{kind: "query", fragment: "INSERT INTO file_reconciliation_finding"}
	unpinned := reconciliationBatch21Step{kind: "query", fragment: "FROM question_reference_manifest_item", columns: 1, rows: [][]driver.Value{{false}}}
	// 历史删除状态不是留存授权。即使对象内容仍完整，巡检也不得调用 Remove；对象已缺失时也不得结案。
	for _, status := range []string{LifecyclePendingDelete, LifecycleDeleteFailed} {
		t.Run(status+"/verified", func(t *testing.T) {
			assertFileReconciliationBranchOrder(t, fileReconciliationBranchCase{
				lifecycle: status,
				steps:     []reconciliationBatch21Step{{kind: "stat"}, {kind: "get"}, {kind: "close"}, unpinned, finding},
				codes:     []string{"delete_cleanup_pending"},
			})
		})
		t.Run(status+"/missing", func(t *testing.T) {
			assertFileReconciliationBranchOrder(t, fileReconciliationBranchCase{
				lifecycle: status,
				steps:     []reconciliationBatch21Step{{kind: "stat", err: ErrObjectNotFound}, finding},
				codes:     []string{"object_missing"},
			})
		})
	}
}

func TestReconciliationRunPagesBeforeOrphans(t *testing.T) {
	now := time.Unix(1, 0)
	assetRow := []driver.Value{"asset", "tenant", "", "", "", "owner", "", "file", "text/plain", int64(1), "", "bucket", "tenant/tenant/file", "private", "", LifecycleActive, int64(7), "", int64(0), nil, nil, false, nil, now}
	r := newReconciliationBatch21(t, []reconciliationBatch21Step{
		reconciliationLockStep("pg_try_advisory_lock"),
		{kind: "query", fragment: "INSERT INTO file_reconciliation_run", columns: 4, rows: [][]driver.Value{{"run", "report", "running", now}}},
		{kind: "query", fragment: "ORDER BY id LIMIT $2", columns: 24, rows: [][]driver.Value{assetRow}, args: []any{"", int64(1)}},
		{kind: "stat", err: ErrObjectNotFound},
		{kind: "query", fragment: "INSERT INTO file_reconciliation_finding"},
		{kind: "query", fragment: "ORDER BY id LIMIT $2", columns: 24, args: []any{"asset", int64(1)}},
		{kind: "list"},
		{kind: "query", fragment: "SELECT EXISTS", columns: 1, rows: [][]driver.Value{{false}}, args: []any{"bucket", "tenant/orphan"}},
		{kind: "query", fragment: "INSERT INTO file_reconciliation_finding", args: []any{"run", "", "", "bucket", "tenant/orphan", "orphan_object", []byte(`{"size_bytes":1}`), false}},
		{kind: "query", fragment: "UPDATE file_reconciliation_run", columns: 1, rows: [][]driver.Value{{now}}, args: []any{"run", "completed", int64(1), int64(1), int64(2), int64(0), ""}},
		reconciliationLockStep("pg_advisory_unlock"),
	})
	run, err := r.Run(context.Background(), ReconciliationOptions{Bucket: "bucket", BatchSize: 1})
	if err != nil || run.ScannedAssets != 1 || run.ScannedObjects != 1 || run.FindingCount != 2 || run.RepairedCount != 0 {
		t.Fatalf("run=%#v, error=%v", run, err)
	}
}

func TestReconciliationFinishKeepsScopeAndFirstError(t *testing.T) {
	type scopeKey struct{}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), scopeKey{}, "maintenance"))
	defer cancel()
	firstErr, finishErr := errors.New("scan failed"), errors.New("finish failed")
	r := newReconciliationBatch21(t, []reconciliationBatch21Step{
		reconciliationLockStep("pg_try_advisory_lock"),
		{kind: "query", fragment: "INSERT INTO file_reconciliation_run", columns: 4, rows: [][]driver.Value{{"run", "report", "running", time.Unix(1, 0)}}},
		{kind: "query", fragment: "FROM file_asset", err: firstErr, check: func(context.Context) { cancel() }},
		{kind: "query", fragment: "UPDATE file_reconciliation_run", err: finishErr, check: func(ctx context.Context) {
			if ctx.Err() != nil || ctx.Value(scopeKey{}) != "maintenance" {
				t.Errorf("finish lost context scope: %v", ctx.Err())
			}
		}},
		reconciliationLockStep("pg_advisory_unlock"),
	})
	run, err := r.Run(ctx, ReconciliationOptions{Bucket: "bucket"})
	if !errors.Is(err, firstErr) || !errors.Is(err, finishErr) || run.Status != "running" {
		t.Fatalf("run=%#v, error=%v", run, err)
	}
	if run.CompletedAt != nil {
		t.Fatalf("unexpected completed_at: %v", run.CompletedAt)
	}
}

func TestReconciliationDoesNotRecordUnverifiedCompletion(t *testing.T) {
	now := time.Unix(1, 0)
	createRun := reconciliationBatch21Step{kind: "query", fragment: "INSERT INTO file_reconciliation_run", columns: 4,
		rows: [][]driver.Value{{"run", "report", "running", now}}}
	t.Run("panic still fails the report and reaches the supervisor", func(t *testing.T) {
		failure := errors.New("synthetic scan panic")
		r := newReconciliationBatch21(t, []reconciliationBatch21Step{
			reconciliationLockStep("pg_try_advisory_lock"), createRun,
			{kind: "query", fragment: "FROM file_asset"},
			{kind: "list", check: func(context.Context) { panic(failure) }},
			{kind: "query", fragment: "UPDATE file_reconciliation_run", columns: 1, rows: [][]driver.Value{{now}},
				args: []any{"run", "failed", int64(0), int64(0), int64(0), int64(0), "reconciliation interrupted before scan completed"}},
			reconciliationLockStep("pg_advisory_unlock"),
		})
		defer func() {
			if recovered := recover(); recovered != failure {
				t.Errorf("expected original panic, got %v", recovered)
			}
		}()
		_, _ = r.Run(t.Context(), ReconciliationOptions{Bucket: "bucket"})
	})
	t.Run("completed scan with unconfirmed database write", func(t *testing.T) {
		finishErr := errors.New("finish write failed")
		r := newReconciliationBatch21(t, []reconciliationBatch21Step{
			reconciliationLockStep("pg_try_advisory_lock"), createRun,
			{kind: "query", fragment: "FROM file_asset"},
			{kind: "list"},
			{kind: "query", fragment: "SELECT EXISTS", columns: 1, rows: [][]driver.Value{{true}}},
			{kind: "query", fragment: "UPDATE file_reconciliation_run", err: finishErr,
				args: []any{"run", "completed", int64(0), int64(1), int64(0), int64(0), ""}},
			reconciliationLockStep("pg_advisory_unlock"),
		})
		run, err := r.Run(t.Context(), ReconciliationOptions{Bucket: "bucket"})
		if !errors.Is(err, finishErr) || run.Status != "running" || run.CompletedAt != nil || run.ScannedObjects != 1 {
			t.Fatalf("run=%#v, error=%v", run, err)
		}
	})
}

func TestReconciliationDiscardsConnectionWithUnknownLockState(t *testing.T) {
	lockErr := errors.New("lock round trip failed")
	scanErr := errors.New("scan failed")
	t.Run("acquire", func(t *testing.T) {
		r := newReconciliationBatch21(t, []reconciliationBatch21Step{
			{kind: "query", fragment: "pg_try_advisory_lock", err: lockErr},
		})
		run, err := r.Run(t.Context(), ReconciliationOptions{Bucket: "bucket"})
		if !errors.Is(err, lockErr) || run.ID != "" || r.pool.Stats().OpenConnections != 0 {
			t.Fatalf("acquire result: run=%+v err=%v pool=%+v", run, err, r.pool.Stats())
		}
	})
	t.Run("release", func(t *testing.T) {
		now := time.Unix(1, 0)
		r := newReconciliationBatch21(t, []reconciliationBatch21Step{
			reconciliationLockStep("pg_try_advisory_lock"),
			{kind: "query", fragment: "INSERT INTO file_reconciliation_run", columns: 4, rows: [][]driver.Value{{"run", "report", "running", now}}},
			{kind: "query", fragment: "FROM file_asset", err: scanErr},
			{kind: "query", fragment: "UPDATE file_reconciliation_run", columns: 1, rows: [][]driver.Value{{now}}},
			{kind: "query", fragment: "pg_advisory_unlock", err: lockErr},
		})
		run, err := r.Run(t.Context(), ReconciliationOptions{Bucket: "bucket"})
		if !errors.Is(err, scanErr) || !errors.Is(err, lockErr) || run.Status != "failed" || r.pool.Stats().OpenConnections != 0 {
			t.Fatalf("release result: run=%+v err=%v pool=%+v", run, err, r.pool.Stats())
		}
	})
}

func reconciliationLockStep(operation string) reconciliationBatch21Step {
	return reconciliationBatch21Step{kind: "query", fragment: operation, columns: 1, rows: [][]driver.Value{{true}},
		args: []any{int64(reconciliationLockNamespace), int64(reconciliationLockTask)}}
}

type fileReconciliationBranchCase struct {
	name, lifecycle string
	prefixMismatch  bool
	steps           []reconciliationBatch21Step
	codes           []string
	repaired        bool
	err             error
}

func assertFileReconciliationBranchOrder(t *testing.T, test fileReconciliationBranchCase) {
	t.Helper()
	asset := FileAsset{ID: "asset", TenantID: "tenant", OwnerType: "generic", StorageBucket: "bucket", StorageKey: "tenant/tenant/file", SizeBytes: 1,
		HashSHA256: "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881", Lifecycle: test.lifecycle, Revision: 7}
	if test.prefixMismatch {
		asset.StorageKey = "tenant/other/file"
	}
	findings, err := newReconciliationBatch21(t, test.steps).inspectAsset(context.Background(), "run", asset, ReconciliationOptions{Repair: true, StaleAfter: time.Hour})
	if !errors.Is(err, test.err) || len(findings) != len(test.codes) {
		t.Fatalf("findings=%#v, error=%v; want codes=%v, error=%v", findings, err, test.codes, test.err)
	}
	for i, finding := range findings {
		identity := []string{finding.RunID, finding.TenantID, finding.FileAssetID, finding.Bucket, finding.Key}
		wantIdentity := []string{"run", asset.TenantID, asset.ID, asset.StorageBucket, asset.StorageKey}
		if !reflect.DeepEqual(identity, wantIdentity) || finding.Code != test.codes[i] || finding.Repaired != (test.repaired && i == len(findings)-1) {
			t.Errorf("unexpected finding: %#v", finding)
		}
	}
}

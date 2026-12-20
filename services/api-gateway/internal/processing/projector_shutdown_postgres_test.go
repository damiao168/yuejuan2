package processing

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresProjectorGracefulShutdownReleasesLeaseToAnotherReplica(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	admin := stdlib.OpenDB(*cfg)
	defer admin.Close()
	schema := "processing_projection_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Errorf("remove projection fixture schema: %v", err)
		}
	}()
	cfg.RuntimeParams["search_path"] = schema
	first, second := stdlib.OpenDB(*cfg), stdlib.OpenDB(*cfg)
	defer first.Close()
	defer second.Close()
	first.SetMaxOpenConns(1)
	second.SetMaxOpenConns(1)

	tenantID, examID := uuid.NewString(), uuid.NewString()
	// 归档考试只确认投影版本。测试复用实际投影游标结构，把范围限定在租约和停机的交接。
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{query: `CREATE TABLE exam(tenant_id uuid,id uuid,status text,archived_at timestamptz,exam_session_id uuid,PRIMARY KEY (tenant_id,id))`},
		{query: `CREATE TABLE processing_projection_cursor (LIKE public.processing_projection_cursor INCLUDING ALL)`},
		{query: `INSERT INTO exam(tenant_id,id,status,archived_at) VALUES($1,$2,'archived',clock_timestamp())`, args: []any{tenantID, examID}},
		{query: `INSERT INTO processing_projection_cursor(tenant_id,exam_id,requested_version,projected_version) VALUES($1,$2,2,1)`, args: []any{tenantID, examID}},
	} {
		if _, err := first.ExecContext(ctx, statement.query, statement.args...); err != nil {
			t.Fatal(err)
		}
	}
	var backendPID int
	if err := first.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&backendPID); err != nil {
		t.Fatal(err)
	}
	locker, err := admin.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Rollback()
	if _, err := locker.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1),hashtext($2))`, tenantID, examID); err != nil {
		t.Fatal(err)
	}
	projector := NewProjector(NewPostgresStore(first), ProjectorOptions{Owner: "worker-a", LeaseTTL: 5 * time.Minute})
	replacement := NewPostgresStore(second)
	workerCtx, stopWorker := context.WithCancel(ctx)
	defer stopWorker()
	finished := make(chan error, 1)
	go func() {
		_, err := projector.RunOnce(workerCtx)
		finished <- err
	}()
	// 看到真实的锁等待才发出停机取消。这时领取已提交，而投影事务尚未取得考试锁。
	waitForProjectionAdvisoryLock(t, ctx, locker, backendPID)
	if _, err := second.ExecContext(ctx, `UPDATE processing_projection_cursor SET requested_version=3 WHERE tenant_id=$1 AND exam_id=$2`, tenantID, examID); err != nil {
		t.Fatal(err)
	}
	stopWorker()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected the interrupted projection to return cancellation, got %v", err)
		}
	case <-ctx.Done():
		t.Fatal("projector did not stop after cancellation")
	}

	refresh, ok, err := replacement.ClaimProjection(ctx, "worker-b", time.Minute)
	if err != nil || !ok || refresh.ExamID != examID || refresh.RequestedVersion != 3 || refresh.AttemptCount != 2 {
		t.Fatalf("replacement could not immediately claim the pending version: %#v, claimed=%t, err=%v", refresh, ok, err)
	}
	var projected int64
	if err := second.QueryRowContext(ctx, `SELECT projected_version FROM processing_projection_cursor WHERE tenant_id=$1 AND exam_id=$2`, tenantID, examID).Scan(&projected); err != nil || projected != 1 {
		t.Fatalf("canceled projection acknowledged a version: projected=%d, err=%v", projected, err)
	}
	if err := locker.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := replacement.ApplyProjection(ctx, "worker-b", refresh); err != nil {
		t.Fatal(err)
	}
	if err := second.QueryRowContext(ctx, `SELECT projected_version FROM processing_projection_cursor WHERE tenant_id=$1 AND exam_id=$2`, tenantID, examID).Scan(&projected); err != nil || projected != 3 {
		t.Fatalf("replacement did not acknowledge its version: projected=%d, err=%v", projected, err)
	}
}

func waitForProjectionAdvisoryLock(t *testing.T, ctx context.Context, locker *sql.Tx, backendPID int) {
	t.Helper()
	timer := time.NewTicker(10 * time.Millisecond)
	defer timer.Stop()
	for {
		var waiting bool
		err := locker.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks
WHERE pid=$1 AND locktype='advisory' AND NOT granted)`, backendPID).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("projector did not reach the advisory lock after claiming")
		case <-timer.C:
		}
	}
}

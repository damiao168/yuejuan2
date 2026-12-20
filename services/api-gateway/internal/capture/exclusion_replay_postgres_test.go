package capture

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

type exclusionReplayCaller int

const (
	firstExclusionCaller exclusionReplayCaller = iota + 1
	secondExclusionCaller
)

type exclusionReplayContextKey struct{}

type exclusionReplayTrace struct {
	firstLocked, secondWaiting chan uint32
	finishFirst                chan struct{}
}

func (trace *exclusionReplayTrace) TraceQueryStart(ctx context.Context, conn *pgx.Conn, query pgx.TraceQueryStartData) context.Context {
	switch ctx.Value(exclusionReplayContextKey{}) {
	case firstExclusionCaller:
		if strings.HasPrefix(query.SQL, "SELECT id::text FROM capture_file") && strings.Contains(query.SQL, "ORDER BY id FOR UPDATE") {
			trace.firstLocked <- conn.PgConn().PID()
			select {
			case <-trace.finishFirst:
			case <-ctx.Done():
			}
		}
	case secondExclusionCaller:
		if strings.HasPrefix(query.SQL, "SELECT status FROM capture_batch") && strings.Contains(query.SQL, "FOR UPDATE") {
			trace.secondWaiting <- conn.PgConn().PID()
		}
	}
	return ctx
}

func (*exclusionReplayTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPostgresCaptureExclusionConcurrentReplayUsesCommittedReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		wantErr      error
	}{
		{name: "same_command", reason: "扫描错组"},
		{name: "different_command", reason: "其他原因", wantErr: ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixtureCtx, fixture := captureRecoveryRemediationDB(t)
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := fixture.ExecContext(fixtureCtx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			for _, table := range []string{"answer_segment", "submission_page", "ai_grade", "human_grade", "question_grade", "final_grade", "subjective_grading_run", "scoring_run_item", "page_template_match_run", "capture_operation", "capture_collection"} {
				exec(`CREATE TABLE ` + table + ` (LIKE public.` + table + ` INCLUDING ALL)`)
			}
			tenant, exam, batch, actor, group := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
			requested, peer, replacement := uuid.NewString(), uuid.NewString(), uuid.NewString()
			exec(`INSERT INTO capture_collection(tenant_id,exam_id) VALUES($1,$2)`, tenant, exam)
			exec(`INSERT INTO capture_batch(id,tenant_id,exam_id,name,source_type,operator_id,status,file_count,page_count)
VALUES($1,$2,$3,'synthetic replay','web_upload',$4,'needs_review',3,2)`, batch, tenant, exam, actor)
			for i, fileID := range []string{requested, peer} {
				asset := uuid.NewString()
				exec(`INSERT INTO capture_file(id,tenant_id,capture_batch_id,file_asset_id,original_name,content_type,sha256,byte_size,page_count,idempotency_key,uploaded_by,status,upload_group_id,upload_group_file_count,upload_group_file_index,pages_per_student)
VALUES($1,$2,$3,$4,'synthetic.png','image/png',repeat('a',64),10,1,$1::uuid::text,$5,'completed',$6,2,$7,2)`,
					fileID, tenant, batch, asset, actor, group, i+1)
				exec(`INSERT INTO capture_page(tenant_id,capture_batch_id,capture_file_id,source_index,sequence_no,decoded_file_asset_id,status)
VALUES($1,$2,$3,1,$4,$5,'ready')`, tenant, batch, fileID, i+1, asset)
			}
			exec(`INSERT INTO capture_file(id,tenant_id,capture_batch_id,file_asset_id,original_name,content_type,sha256,byte_size,idempotency_key,uploaded_by,status)
VALUES($1,$2,$3,$4,'replacement.png','image/png',repeat('a',64),10,$1::uuid::text,$5,'duplicate')`,
				replacement, tenant, batch, uuid.NewString(), actor)

			ctx, cancel := context.WithTimeout(fixtureCtx, 15*time.Second)
			defer cancel()
			trace := &exclusionReplayTrace{firstLocked: make(chan uint32, 1), secondWaiting: make(chan uint32, 1), finishFirst: make(chan struct{})}
			cfg, err := pgx.ParseConfig(os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL"))
			if err != nil {
				t.Fatal(err)
			}
			var searchPath string
			if err := fixture.QueryRowContext(ctx, "SHOW search_path").Scan(&searchPath); err != nil {
				t.Fatal(err)
			}
			cfg.RuntimeParams["search_path"] = searchPath
			cfg.Tracer = trace
			tracedDB := stdlib.OpenDB(*cfg)
			t.Cleanup(func() { _ = tracedDB.Close() })
			store := NewPostgresStore(tracedDB)
			run := func(caller exclusionReplayCaller, reason string) <-chan exclusionReplayResult {
				result := make(chan exclusionReplayResult, 1)
				go func() {
					requestCtx := context.WithValue(ctx, exclusionReplayContextKey{}, caller)
					out, err := store.ExcludeFile(requestCtx, tenant, requested, actor, ExcludeFileInput{Reason: reason, ReplacementFileID: replacement})
					result <- exclusionReplayResult{out, err}
				}()
				return result
			}

			// 第一笔持有批次锁但尚未排除文件。第二笔读到有效文件后，必须在 PostgreSQL 中等待同一行锁。
			const acceptedReason = "扫描错组"
			first := run(firstExclusionCaller, acceptedReason)
			firstPID := awaitExclusionReplayLock(t, ctx, trace.firstLocked, first)
			second := run(secondExclusionCaller, tc.reason)
			secondPID := awaitExclusionReplayLock(t, ctx, trace.secondWaiting, second)
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				var blocked bool
				if err := fixture.QueryRowContext(ctx, "SELECT $1::int = ANY(pg_blocking_pids($2::int))", firstPID, secondPID).Scan(&blocked); err != nil {
					t.Fatal(err)
				}
				if blocked {
					break
				}
				select {
				case result := <-second:
					t.Fatalf("second exclusion returned before waiting for the batch row: %+v", result)
				case <-ticker.C:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			close(trace.finishFirst)
			applied := awaitExclusionReplayResult(t, ctx, first)
			replayed := awaitExclusionReplayResult(t, ctx, second)
			if applied.err != nil || applied.batch.ID != batch || applied.batch.Revision != 2 || applied.batch.FileCount != 1 || applied.batch.PageCount != 0 {
				t.Fatalf("first exclusion did not commit expected batch: batch=%+v error=%v", applied.batch, applied.err)
			}
			if !errors.Is(replayed.err, tc.wantErr) || (tc.wantErr == nil && replayed.batch != applied.batch) ||
				(tc.wantErr != nil && replayed.batch.ID != "") {
				t.Fatalf("unexpected replay result: %+v (first=%+v, want error=%v)", replayed, applied, tc.wantErr)
			}

			// 重放或冲突均不能再写业务台账，也不能再更新页面或批次修订。
			var receipts, correctReceipts, retiredFiles, retiredPages, revision int
			if err := fixture.QueryRowContext(ctx, `SELECT
  (SELECT count(*) FROM capture_operation WHERE tenant_id=$1 AND capture_batch_id=$2),
  (SELECT count(*) FROM capture_operation WHERE tenant_id=$1 AND capture_batch_id=$2 AND target_id=$3
    AND operation='delete' AND target_type='capture_file' AND actor_id=$4 AND reason=$5 AND after_state->>'replacement_file_id'=$6),
  (SELECT count(*) FROM capture_file WHERE tenant_id=$1 AND capture_batch_id=$2 AND deleted_at IS NOT NULL),
  (SELECT count(*) FROM capture_page WHERE tenant_id=$1 AND capture_batch_id=$2 AND status='deleted' AND revision=2),
  (SELECT revision FROM capture_batch WHERE tenant_id=$1 AND id=$2)`, tenant, batch, requested, actor, acceptedReason, replacement).
				Scan(&receipts, &correctReceipts, &retiredFiles, &retiredPages, &revision); err != nil {
				t.Fatal(err)
			}
			if receipts != 1 || correctReceipts != 1 || retiredFiles != 2 || retiredPages != 2 || revision != 2 {
				t.Fatalf("unexpected persisted receipts=%d matching=%d files=%d pages=%d revision=%d",
					receipts, correctReceipts, retiredFiles, retiredPages, revision)
			}
		})
	}
}

type exclusionReplayResult struct {
	batch Batch
	err   error
}

func awaitExclusionReplayLock(t *testing.T, ctx context.Context, pid <-chan uint32, result <-chan exclusionReplayResult) uint32 {
	t.Helper()
	select {
	case arrived := <-pid:
		return arrived
	case completed := <-result:
		t.Fatalf("exclusion returned before expected lock: %+v", completed)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return 0
}

func awaitExclusionReplayResult(t *testing.T, ctx context.Context, result <-chan exclusionReplayResult) exclusionReplayResult {
	t.Helper()
	select {
	case completed := <-result:
		return completed
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return exclusionReplayResult{}
}

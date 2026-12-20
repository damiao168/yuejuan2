package capture

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestCaptureUploadGroupBatchRequiresWholeSubmission(t *testing.T) {
	pages := []uploadGroupPage{{pageID: "original", readyForBatch: true}}
	if canBatchUploadGroup(pages, 0) || canBatchUploadGroup(pages, decodeUploadMaxPages+1) {
		t.Fatal("empty chunk size must not enter batch grouping")
	}
	if !canBatchUploadGroup(pages, 1) || canBatchUploadGroup(append(pages, pages[0]), 1) {
		t.Fatal("shared historical submission page must use sequential grouping")
	}
}

// 第一个文件只有首页且最后才解码。首份答卷跨文件，后续每份都从页号 1 重新开始。
func seedWaitingUploadGroup(t *testing.T, f captureIdentityFixture, n int) (batch, first, group string, pages []DecodedPageInput) {
	t.Helper()
	// LIKE 不复制外键。按迁移 000024 恢复这条约束，质检必须引用迁页后的答卷。
	f.exec(t, `CREATE TABLE submission_page_quality_run (LIKE public.submission_page_quality_run INCLUDING ALL);
ALTER TABLE submission_page_quality_run ADD FOREIGN KEY(tenant_id,submission_id,submission_page_id)
 REFERENCES submission_page(tenant_id,submission_id,id)`)
	batch, first = f.batchAndFile(t)
	second, group := uuid.NewString(), uuid.NewString()
	f.exec(t, `UPDATE capture_file SET status='queued',page_count=0,upload_group_id=$3,
 upload_group_file_count=2,upload_group_file_index=1,pages_per_student=2 WHERE tenant_id=$1 AND id=$2`, f.tenant, first, group)
	f.exec(t, `INSERT INTO capture_file(id,tenant_id,capture_batch_id,file_asset_id,original_name,content_type,sha256,
 byte_size,idempotency_key,uploaded_by,status,upload_group_id,upload_group_file_count,upload_group_file_index,pages_per_student)
VALUES($1,$2,$3,$4,'remainder.pdf','application/pdf',$5,64,'other-file',$6,'queued',$7,2,2,2)`,
		second, f.tenant, batch, uuid.NewString(), fmt.Sprintf("%064x", 900), uuid.NewString(), group)
	pages = make([]DecodedPageInput, n)
	for i := range pages {
		pages[i] = DecodedPageInput{SourceIndex: max(1, i), FileAssetID: uuid.NewString(), SHA256: fmt.Sprintf("%064x", i+1), Width: 100 + i, Height: 200 + i}
	}
	if _, err := f.store.ApplyFileResult(f.ctx, f.tenant, second, pages[1:]); err != nil {
		t.Fatal(err)
	}
	return batch, first, group, pages
}

func TestPostgresCaptureUploadGroupCompletionStatementCount(t *testing.T) {
	for _, n := range []int{2, 32, decodeUploadMaxPages + 2} {
		t.Run(fmt.Sprintf("pages=%d", n), func(t *testing.T) {
			f := newCaptureIdentityFixture(t)
			batch, first, group, pages := seedWaitingUploadGroup(t, f, n)
			if n == 32 {
				assertUploadGroupCommitRollback(t, f, first, pages[:1])
			}

			store, trace := traceCaptureMoveStatements(t, f)
			out, err := store.ApplyFileResult(f.ctx, f.tenant, first, pages[:1])
			if err != nil || out.ID != first || out.Status != "completed" || out.PageCount != 1 {
				t.Fatalf("complete group: file=%+v err=%v", out, err)
			}
			t.Logf("complete two-file group of %d pages in %d submissions: SQL before commit=%d", n, n/2, trace.statements)
			before := f.facts(t)
			if replay, err := f.store.ApplyFileResult(f.ctx, f.tenant, first, pages[:1]); err != nil || replay.ID != first || before != f.facts(t) {
				t.Fatalf("completion replay changed capture facts: %v", err)
			}
			assertCompletedUploadGroup(t, f, batch, group, pages)
			want := 17
			if n > decodeUploadMaxPages {
				// 第二批只增加新卷、两次迁页、质检运行和任务写入。来源锁与旧卷清理仍各做一次。
				want += 5
			}
			if !trace.committed || trace.afterCommit != 0 || trace.statements != want {
				t.Fatalf("complete group trace=%+v, want %d SQL statements before commit", trace, want)
			}
		})
	}
}

func assertUploadGroupCommitRollback(t *testing.T, f captureIdentityFixture, file string, pages []DecodedPageInput) {
	t.Helper()
	// 延迟约束在提交时确认所有迁页、质检任务及旧答卷清理已经执行，再拒绝提交。
	f.exec(t, `CREATE FUNCTION reject_finished_upload_group() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.page_count<>32 OR NEW.submission_count<>16 OR
   (SELECT count(*) FROM agent_worker_task WHERE tenant_id=NEW.tenant_id AND source_type='image_quality_run')<>32 OR
   (SELECT count(*) FROM submission WHERE tenant_id=NEW.tenant_id AND deleted_at IS NOT NULL)<>2 THEN
  RAISE EXCEPTION 'group not fully materialized';
 END IF;
 RAISE EXCEPTION 'synthetic upload group commit failure';
END $$;
CREATE CONSTRAINT TRIGGER reject_finished_upload_group AFTER UPDATE ON capture_batch
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_finished_upload_group()`)
	before := f.facts(t)
	_, err := f.store.ApplyFileResult(f.ctx, f.tenant, file, pages)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Message != "synthetic upload group commit failure" || before != f.facts(t) {
		t.Fatalf("group commit failure did not restore waiting file and original pages: %v", err)
	}
	var leftover int
	if err := f.db.QueryRowContext(f.ctx, `SELECT (SELECT count(*) FROM submission_page_quality_run)+(SELECT count(*) FROM agent_worker_task)`).Scan(&leftover); err != nil || leftover != 0 {
		t.Fatalf("rollback left %d quality records: %v", leftover, err)
	}
	f.exec(t, "DROP TRIGGER reject_finished_upload_group ON capture_batch")
}

func assertCompletedUploadGroup(t *testing.T, f captureIdentityFixture, batch, group string, pages []DecodedPageInput) {
	t.Helper()
	input, err := json.Marshal(pages)
	if err != nil {
		t.Fatal(err)
	}
	// 这些表刚在独立测试 schema 中创建。提交后先收集行数，避免校验查询按空表估算多表连接。
	if len(pages) > decodeUploadMaxPages {
		f.exec(t, `ANALYZE capture_file, capture_page, submission, submission_page, submission_page_quality_run, agent_worker_task`)
	}
	// 逐页核对上传顺序、原始批次序号、内部占位号和任务来源。每两页只允许关联同一份答卷。
	var pairs, active, retired, runs, tasks int
	err = f.db.QueryRowContext(f.ctx, `
WITH expected AS (
 SELECT p, pos, (pos-1)/2 AS pair_no, 1+(pos-1)%2 AS page_no
 FROM jsonb_array_elements($4::jsonb) WITH ORDINALITY AS src(p,pos)
), matched AS (
 SELECT e.pair_no, s.id AS target, cp.id AS page
 FROM expected e
 JOIN capture_file cf ON cf.tenant_id=$1 AND cf.capture_batch_id=$2 AND cf.upload_group_id=$3
  AND cf.upload_group_file_index=CASE WHEN e.pos=1 THEN 1 ELSE 2 END
 JOIN capture_page cp ON cp.tenant_id=cf.tenant_id AND cp.capture_file_id=cf.id AND cp.source_index=(e.p->>'source_index')::int
 JOIN submission s ON s.tenant_id=cp.tenant_id AND s.id=cp.submission_id AND s.deleted_at IS NULL
 JOIN submission_page sp ON sp.tenant_id=s.tenant_id AND sp.submission_id=s.id AND sp.id=cp.submission_page_id
 JOIN submission_page_quality_run r ON r.tenant_id=s.tenant_id AND r.submission_id=s.id AND r.submission_page_id=sp.id
 JOIN agent_worker_task t ON t.tenant_id=s.tenant_id AND t.source_id=r.id AND t.source_type='image_quality_run'
 WHERE s.source_type='image_upload' AND s.status='pages_uploaded' AND s.identity_status='unassigned' AND s.collected_by=$5
  AND s.expected_page_count=2 AND s.actual_page_count=2 AND s.quality_status='unchecked'
  AND sp.page_no=1000000+e.page_no AND sp.quality_status='unchecked' AND sp.file_asset_id=(e.p->>'file_asset_id')::uuid
  AND cp.sequence_no=CASE WHEN e.pos=1 THEN jsonb_array_length($4::jsonb) ELSE e.pos-1 END
  AND cp.assigned_page_no=e.page_no AND cp.status='quality_checking' AND cp.revision=2 AND cp.decoded_file_asset_id=sp.file_asset_id
  AND cp.page_identity @> jsonb_build_object('grouping_status','complete','upload_group_id',cf.upload_group_id,'expected_pages',2,
    'received_pages',2,'upload_page_no',e.page_no,'sha256',e.p->>'sha256','width',e.p->'width','height',e.p->'height')
  AND r.processing_status='pending' AND r.source_file_asset_id=sp.file_asset_id AND r.source_sha256=e.p->>'sha256'
  AND t.created_by=$5 AND t.idempotency_key='capture-quality:'||cp.id::text||':'||r.source_sha256 AND t.dedupe_key=t.idempotency_key
  AND t.payload @> jsonb_build_object('run_id',r.id,'submission_id',s.id,'submission_page_id',sp.id,'capture_page_id',cp.id,
    'page_no',e.page_no,'source_file_asset_id',sp.file_asset_id,'source_sha256',r.source_sha256)
)
SELECT (SELECT count(DISTINCT target) FROM
 (SELECT pair_no,target FROM matched GROUP BY pair_no,target HAVING count(DISTINCT page)=2) pairs),
 (SELECT count(*) FROM submission WHERE tenant_id=$1 AND deleted_at IS NULL),
 (SELECT count(*) FROM submission WHERE tenant_id=$1 AND deleted_at IS NOT NULL),
 (SELECT count(*) FROM submission_page_quality_run WHERE tenant_id=$1),
 (SELECT count(*) FROM agent_worker_task WHERE tenant_id=$1)`, f.tenant, batch, group, input, f.actor).Scan(&pairs, &active, &retired, &runs, &tasks)
	if err != nil || pairs != len(pages)/2 || active != pairs || retired != 2 || runs != len(pages) || tasks != len(pages) {
		t.Fatalf("group pairs=%d active=%d retired=%d runs=%d tasks=%d err=%v", pairs, active, retired, runs, tasks, err)
	}
}

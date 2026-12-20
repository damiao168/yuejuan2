package capture

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestCaptureDecodeBatchRequiresContiguousSourcePagesBeforeLocking(t *testing.T) {
	// 无条码批写直接用源页号作为答卷页号，重复、跳号或乱序必须在首次落库前拒绝。
	for _, order := range [][]int{{1, 1}, {1, 3}, {2, 1}} {
		store, _ := collectionProbeStore(t, []collectionSQLStep{{kind: "begin"}, {kind: "rollback"}})
		pages := []DecodedPageInput{
			{SourceIndex: order[0], FileAssetID: "one", SHA256: "one", Width: 10, Height: 20},
			{SourceIndex: order[1], FileAssetID: "two", SHA256: "two", Width: 10, Height: 20},
		}
		if _, err := store.ApplyFileResult(t.Context(), "tenant", "file", pages); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("source order %v: got %v, want invalid input", order, err)
		}
	}
}

func TestCaptureDecodeBatchBindsQualityToPageIDs(t *testing.T) {
	scope := decodedFileScope{submissionID: "new-submission"}
	pages := []DecodedPageInput{
		{SourceIndex: 3, FileAssetID: "asset", SHA256: "same-image", Width: 100, Height: 200},
		{SourceIndex: 4, FileAssetID: "asset", SHA256: "same-image", Width: 100, Height: 200},
	}
	// 相同图片可以出现在不同页，不能用资产或摘要把两个质检任务合成一个。
	rows, tasks := buildUnmarkedPages(scope, pages)
	if len(rows) != 2 || len(tasks) != 2 || rows[0].CapturePageID == rows[1].CapturePageID ||
		rows[0].SubmissionPageID == rows[1].SubmissionPageID || tasks[0]["run_id"] == tasks[1]["run_id"] {
		t.Fatalf("repeated source images must have independent page and run IDs: %+v %+v", rows, tasks)
	}
	for i, row := range rows {
		task := tasks[i]
		if row.Status != "quality_checking" || task["capture_page_id"] != row.CapturePageID ||
			task["submission_page_id"] != row.SubmissionPageID || task["submission_id"] != scope.submissionID ||
			task["page_no"] != pages[i].SourceIndex || task["source_file_asset_id"] != pages[i].FileAssetID ||
			task["profile_name"] != "opencv-default" || task["profile_version"] != "v2" ||
			task["profile_config_hash"] != "sha256:opencv-default-v2-local-focus-hard-gates" ||
			task["metric_schema_version"] != "image-quality-metrics-v2" || task["report_schema_version"] != "image-quality-report-v2" {
			t.Fatalf("incorrect quality task for page %+v: %+v", row, task)
		}
	}
	scope.file = File{UploadGroupID: "group", PagesPerStudent: 2}
	rows, tasks = buildUnmarkedPages(scope, pages)
	if len(tasks) != 0 || rows[0].Status != "decoded" || rows[0].Identity["grouping_status"] != "waiting_files" ||
		rows[0].Identity["expected_pages"] != 2 || rows[0].Identity["upload_group_id"] != "group" {
		t.Fatalf("grouped pages must wait for grouping: %+v %+v", rows, tasks)
	}
}

func TestPostgresCaptureDecodeBatchLegacyChunkRollback(t *testing.T) {
	f := newCaptureIdentityFixture(t)
	f.exec(t, "CREATE TABLE submission_page_quality_run (LIKE public.submission_page_quality_run INCLUDING ALL)")
	_, file := f.batchAndFile(t)
	f.exec(t, "UPDATE capture_file SET status='queued',page_count=0 WHERE id=$1", file)
	pages := make([]DecodedPageInput, decodeUploadMaxPages+1)
	for i := range pages {
		pages[i] = DecodedPageInput{SourceIndex: i + 1, FileAssetID: uuid.NewString(), SHA256: fmt.Sprintf("%064x", i+1), Width: 100, Height: 200}
	}
	// 旧入口允许超过一批。模拟第二批有一页被触发器静默跳过，不能留下已写完的首批。
	f.exec(t, `CREATE FUNCTION skip_last_decode_page() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.source_index=(SELECT expected_page_count FROM submission WHERE tenant_id=NEW.tenant_id AND id=NEW.submission_id) THEN
  RETURN NULL;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER skip_last_decode_page BEFORE INSERT ON capture_page FOR EACH ROW EXECUTE FUNCTION skip_last_decode_page()`)
	before := f.facts(t)
	if _, err := f.store.ApplyFileResult(f.ctx, f.tenant, file, pages); !errors.Is(err, ErrConflict) || f.facts(t) != before {
		t.Fatalf("missing last page did not roll back both chunks: %v", err)
	}
	f.exec(t, "DROP TRIGGER skip_last_decode_page ON capture_page")
	store, trace := traceCaptureMoveStatements(t, f)
	if _, err := store.ApplyFileResult(f.ctx, f.tenant, file, pages); err != nil {
		t.Fatal(err)
	}
	var inOrder, runs, tasks int
	err := f.db.QueryRowContext(f.ctx, `SELECT count(*),
 (SELECT count(*) FROM submission_page_quality_run WHERE tenant_id=$1),
 (SELECT count(*) FROM agent_worker_task WHERE tenant_id=$1)
FROM capture_page cp JOIN submission_page sp ON sp.tenant_id=cp.tenant_id AND sp.id=cp.submission_page_id
WHERE cp.tenant_id=$1 AND cp.capture_file_id=$2 AND cp.source_index=cp.sequence_no AND cp.source_index=sp.page_no`, f.tenant, file).Scan(&inOrder, &runs, &tasks)
	if err != nil || inOrder != len(pages) || runs != len(pages) || tasks != len(pages) || !trace.committed || trace.statements != 15 {
		t.Fatalf("legacy chunks pages=%d runs=%d tasks=%d trace=%+v err=%v", inOrder, runs, tasks, trace, err)
	}
}

func TestPostgresCaptureDecodeBatchKeepsMixedSheetEvidence(t *testing.T) {
	f := newCaptureIdentityFixture(t)
	sheet := issuePostgresSheetForReprint(t, f)
	f.exec(t, "CREATE TABLE submission_page_quality_run (LIKE public.submission_page_quality_run INCLUDING ALL)")
	_, file := f.batchAndFile(t)
	f.exec(t, "UPDATE capture_file SET status='queued',page_count=0 WHERE id=$1", file)
	// 第一张没有条码，第二张的受控条码指向第 1 页。两页都要保留，第一张应转人工复核。
	pages := []DecodedPageInput{
		{SourceIndex: 1, FileAssetID: uuid.NewString(), SHA256: fmt.Sprintf("%064x", 1), Width: 100, Height: 200},
		{SourceIndex: 2, FileAssetID: uuid.NewString(), SHA256: fmt.Sprintf("%064x", 2), Width: 100, Height: 200,
			Barcodes: []BarcodeObservation{{Format: "QR", Text: sheet.Pages[0].Value, Polygon: []map[string]int{
				{"x": 0, "y": 0}, {"x": 10, "y": 0}, {"x": 10, "y": 10}, {"x": 0, "y": 10},
			}}}},
	}
	if _, err := f.store.ApplyFileResult(f.ctx, f.tenant, file, pages); err != nil {
		t.Fatal(err)
	}
	var matched int
	err := f.db.QueryRowContext(f.ctx, `SELECT count(*)
FROM capture_page cp
JOIN submission s ON s.tenant_id=cp.tenant_id AND s.id=cp.submission_id AND s.student_id=$3 AND s.identity_status='matched'
JOIN submission_page sp ON sp.tenant_id=cp.tenant_id AND sp.id=cp.submission_page_id AND sp.page_no=cp.source_index
JOIN submission_page_quality_run r ON r.tenant_id=sp.tenant_id AND r.submission_page_id=sp.id
JOIN agent_worker_task t ON t.tenant_id=r.tenant_id AND t.source_id=r.id AND (t.payload->>'page_no')::int=cp.source_index
WHERE cp.tenant_id=$1 AND cp.capture_file_id=$2 AND cp.assigned_page_no=1 AND
 ((cp.source_index=1 AND cp.status='needs_review' AND cp.page_identity->>'barcode_conflict_code'='unbound_page_in_controlled_sheet')
 OR (cp.source_index=2 AND cp.status='quality_checking' AND cp.sheet_serial=$4 AND cp.page_identity->>'barcode_status'='verified'))`,
		f.tenant, file, f.student, sheet.SheetSerial).Scan(&matched)
	if err != nil || matched != len(pages) {
		t.Fatalf("controlled and unmarked page evidence matched=%d err=%v", matched, err)
	}
}

func TestPostgresCaptureDecodeBatchStatementCount(t *testing.T) {
	for _, n := range []int{2, 32} {
		for _, grouped := range []bool{false, true} {
			t.Run(fmt.Sprintf("pages=%d/waiting_group=%t", n, grouped), func(t *testing.T) {
				f := newCaptureIdentityFixture(t)
				f.exec(t, "CREATE TABLE submission_page_quality_run (LIKE public.submission_page_quality_run INCLUDING ALL)")
				batch, previous := f.batchAndFile(t)
				// 批次内已有一页。新文件按源页码从 1 起排，批次序号应接着旧页面。
				f.page(t, batch, previous, f.submission(t, "", 1), 1)
				file := uuid.NewString()
				f.exec(t, `INSERT INTO capture_file(id,tenant_id,capture_batch_id,file_asset_id,original_name,content_type,sha256,byte_size,idempotency_key,uploaded_by,status)
VALUES($1,$2,$3,$4,'synthetic.pdf','application/pdf',$5,64,'new-file',$6,'queued')`, file, f.tenant, batch, uuid.NewString(), fmt.Sprintf("%064x", 999), f.actor)
				group := ""
				want := 11
				if grouped {
					group = uuid.NewString()
					f.exec(t, `UPDATE capture_file SET upload_group_id=$3,upload_group_file_count=2,upload_group_file_index=1,pages_per_student=2
WHERE tenant_id=$1 AND id=$2`, f.tenant, file, group)
					want = 10
				}
				pages := make([]DecodedPageInput, n)
				for i := range pages {
					pages[i] = DecodedPageInput{SourceIndex: i + 1, FileAssetID: uuid.NewString(), SHA256: fmt.Sprintf("%064x", i+1), Width: 100 + i, Height: 200 + i}
				}
				if !grouped && n == 32 {
					assertDecodeBatchFailureRollsBack(t, f, file, pages)
				}
				store, trace := traceCaptureMoveStatements(t, f)
				out, err := store.ApplyFileResult(f.ctx, f.tenant, file, pages)
				if err != nil || out.Status != "completed" || out.PageCount != n || out.ID != file {
					t.Fatalf("decode result=%+v error=%v", out, err)
				}
				t.Logf("decode %d pages, waiting_group=%t, SQL statements before commit=%d", n, grouped, trace.statements)
				before := f.facts(t)
				if replay, err := f.store.ApplyFileResult(f.ctx, f.tenant, file, pages); err != nil || replay.ID != file || before != f.facts(t) {
					t.Fatalf("decode replay changed capture facts: %v", err)
				}
				assertDecodedBatchPages(t, f, file, group, pages)
				if !trace.committed || trace.afterCommit != 0 || trace.statements != want {
					t.Fatalf("decode SQL counts=%+v want %d statements before commit", trace, want)
				}
			})
		}
	}
}

func assertDecodedBatchPages(t *testing.T, f captureIdentityFixture, file, group string, pages []DecodedPageInput) {
	t.Helper()
	input, err := json.Marshal(pages)
	if err != nil {
		t.Fatal(err)
	}
	// 用每页不同的尺寸和摘要核对页、质检运行与任务绑定，避免只数行数而漏掉错位。
	var matched, runs, tasks int
	err = f.db.QueryRowContext(f.ctx, `
SELECT count(*),
 (SELECT count(*) FROM submission_page_quality_run WHERE tenant_id=$1),
 (SELECT count(*) FROM agent_worker_task WHERE tenant_id=$1)
FROM jsonb_to_recordset($3::jsonb) p(source_index int,file_asset_id uuid,sha256 text,width int,height int)
JOIN capture_page cp ON cp.tenant_id=$1 AND cp.capture_file_id=$2 AND cp.source_index=p.source_index
JOIN submission_page sp ON sp.tenant_id=cp.tenant_id AND sp.id=cp.submission_page_id AND sp.submission_id=cp.submission_id
LEFT JOIN submission_page_quality_run r ON r.tenant_id=sp.tenant_id AND r.submission_id=sp.submission_id AND r.submission_page_id=sp.id
LEFT JOIN agent_worker_task t ON t.tenant_id=r.tenant_id AND t.source_id=r.id
WHERE cp.assigned_page_no=p.source_index AND cp.sequence_no=p.source_index+1 AND sp.page_no=p.source_index
 AND cp.decoded_file_asset_id=p.file_asset_id AND sp.file_asset_id=p.file_asset_id AND sp.quality_status='unchecked'
 AND cp.match_candidates='[]' AND cp.page_identity @> jsonb_build_object('decoder','page-processing','width',p.width,'height',p.height,
 'sha256',p.sha256,'barcode_status','none','barcode_observations','[]'::jsonb)
 AND CASE WHEN $4::text<>'' THEN
  cp.status='decoded' AND cp.page_identity @> jsonb_build_object('grouping_status','waiting_files','expected_pages',2,'upload_group_id',$4::text)
 ELSE cp.status='quality_checking' AND r.processing_status='pending' AND r.source_file_asset_id=p.file_asset_id AND r.source_sha256=p.sha256
  AND t.source_type='image_quality_run' AND t.created_by=$5 AND t.queue_name='image-quality' AND t.payload_schema_version='image-quality.v1'
  AND t.idempotency_key='capture-quality:'||cp.id::text||':'||p.sha256 AND t.dedupe_key=t.idempotency_key
  AND t.payload=jsonb_build_object('run_id',r.id,'submission_id',sp.submission_id,'submission_page_id',sp.id,'capture_page_id',cp.id,
   'page_no',p.source_index,'source_file_asset_id',p.file_asset_id,'source_sha256',p.sha256,'download_url','/api/v1/files/'||p.file_asset_id::text||'/download',
   'profile_name',r.profile_name,'profile_version',r.profile_version,'profile_config_hash',r.profile_config_hash,
   'metric_schema_version',r.metric_schema_version,'report_schema_version',r.report_schema_version)
 END`, f.tenant, file, input, group, f.actor).Scan(&matched, &runs, &tasks)
	wantQuality := len(pages)
	if group != "" {
		wantQuality = 0
	}
	if err != nil || matched != len(pages) || runs != wantQuality || tasks != wantQuality {
		t.Fatalf("matching pages=%d runs=%d tasks=%d want %d pages and %d runs/tasks, err=%v", matched, runs, tasks, len(pages), wantQuality, err)
	}
}

func assertDecodeBatchFailureRollsBack(t *testing.T, f captureIdentityFixture, file string, pages []DecodedPageInput) {
	t.Helper()
	// 最后一页任务入队失败后，文件、收卷版本和前面各页的质检记录都应恢复，随后可重试。
	f.exec(t, `CREATE FUNCTION reject_last_decode_task() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF (NEW.payload->>'page_no')::int=(SELECT count(*) FROM capture_page WHERE tenant_id=NEW.tenant_id AND submission_id=(NEW.payload->>'submission_id')::uuid)
 AND (NEW.payload->>'page_no')::int=32 THEN
   RAISE EXCEPTION 'synthetic final decode task failure';
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER reject_last_decode_task BEFORE INSERT ON agent_worker_task FOR EACH ROW EXECUTE FUNCTION reject_last_decode_task()`)
	before := f.facts(t)
	_, err := f.store.ApplyFileResult(f.ctx, f.tenant, file, pages)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Message != "synthetic final decode task failure" || before != f.facts(t) {
		t.Fatalf("last task failure did not roll back decode: %v", err)
	}
	var left int
	if err := f.db.QueryRowContext(f.ctx, `SELECT (SELECT count(*) FROM submission_page_quality_run)+(SELECT count(*) FROM agent_worker_task)`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("failed decode left %d quality rows: %v", left, err)
	}
	f.exec(t, "DROP TRIGGER reject_last_decode_task ON agent_worker_task")
}

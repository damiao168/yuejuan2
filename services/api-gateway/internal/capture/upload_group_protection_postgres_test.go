package capture

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPostgresCaptureUploadGroupPreservesManualChanges(t *testing.T) {
	for _, change := range []string{"matched", "unknown_with_barcode", "reordered", "deleted", "pending_quality"} {
		t.Run(change, func(t *testing.T) {
			f := newCaptureIdentityFixture(t)
			n := 2
			if change == "deleted" {
				// 三页删一页后剩余页数刚好满足齐套，仍不能把人工删页当作原始上传顺序。
				n = 3
				f.exec(t, "CREATE TABLE answer_segment (LIKE public.answer_segment INCLUDING ALL)")
			}
			batch, first, _, pages := seedWaitingUploadGroup(t, f, n)
			waiting, err := f.store.ListPages(f.ctx, f.tenant, batch)
			if err != nil || len(waiting) != n-1 {
				t.Fatalf("waiting pages=%d err=%v", len(waiting), err)
			}
			p := waiting[0]
			wantRuns := 0
			switch change {
			case "matched":
				_, err = f.store.ConfirmStudentMatch(f.ctx, f.tenant, p.SubmissionID, f.actor, ConfirmStudentMatchInput{
					StudentID: f.student, Revision: 1, Reason: "manual match before last file",
				})
			case "unknown_with_barcode":
				// 最后到达的文件带有效条码，逐卷路径也不能覆盖另一张的人工身份决定。
				pages[0].Barcodes = uploadGroupSecondPageBarcode(t, f)
				_, err = f.store.MarkStudentUnknown(f.ctx, f.tenant, p.SubmissionID, f.actor, MarkStudentUnknownInput{
					Revision: 1, Reason: "unreadable name",
				})
			case "reordered":
				sequence := 3
				_, err = f.store.UpdatePage(f.ctx, f.tenant, p.ID, f.actor, UpdatePageInput{Revision: p.Revision, SequenceNo: &sequence})
			case "deleted":
				_, err = f.store.DeletePage(f.ctx, f.tenant, p.ID, f.actor, PageLifecycleInput{Revision: p.Revision, Reason: "blank page"})
			case "pending_quality":
				// 人工质检已创建运行，但还没返回结果。迁页会违反 000024 中的答卷页外键。
				f.exec(t, `INSERT INTO submission_page_quality_run(tenant_id,submission_id,submission_page_id,source_file_asset_id,source_sha256,
 processing_status,profile_name,profile_version,profile_config_hash,metric_schema_version,report_schema_version)
 VALUES($1,$2,$3,$4,$5,'pending','manual','v1','config','metrics','report')`,
					f.tenant, p.SubmissionID, p.SubmissionPageID, p.DecodedFileAssetID, pages[1].SHA256)
				wantRuns = 1
			}
			if err != nil {
				t.Fatal(err)
			}
			// 直接比较来源答卷、答卷页和人工修改的字段，允许有效采集页被标记为待复核。
			source := func() string {
				t.Helper()
				var facts string
				err := f.db.QueryRowContext(f.ctx, `SELECT jsonb_agg(jsonb_build_array(
 to_jsonb(s),to_jsonb(sp),cp.id,cp.sequence_no,cp.assigned_page_no,cp.manual_override,cp.revision,cp.status='deleted'
) ORDER BY cp.id)::text
 FROM submission s JOIN submission_page sp ON sp.tenant_id=s.tenant_id AND sp.submission_id=s.id
 JOIN capture_page cp ON cp.tenant_id=s.tenant_id AND cp.submission_id=s.id AND cp.submission_page_id=sp.id
 WHERE s.tenant_id=$1 AND s.id=$2`, f.tenant, p.SubmissionID).Scan(&facts)
				if err != nil {
					t.Fatal(err)
				}
				return facts
			}
			before := source()
			file, err := f.store.ApplyFileResult(f.ctx, f.tenant, first, pages[:1])
			if err != nil || file.Status != "completed" || source() != before {
				t.Fatalf("manual decision lost or decode blocked: file=%+v err=%v", file, err)
			}
			var review, owners, runs, tasks int
			err = f.db.QueryRowContext(f.ctx, `SELECT count(*),count(DISTINCT submission_id),
 (SELECT count(*) FROM submission_page_quality_run WHERE tenant_id=$1),
 (SELECT count(*) FROM agent_worker_task WHERE tenant_id=$1 AND source_type='image_quality_run')
 FROM capture_page WHERE tenant_id=$1 AND capture_batch_id=$2 AND status='needs_review' AND page_identity->>'grouping_status'='identity_conflict'`,
				f.tenant, batch).Scan(&review, &owners, &runs, &tasks)
			if err != nil || review != 2 || owners != 2 || runs != wantRuns || tasks != 0 {
				t.Fatalf("review=%d owners=%d runs=%d tasks=%d err=%v", review, owners, runs, tasks, err)
			}
		})
	}
}

func TestPostgresCaptureUploadGroupLockConflictCanRetry(t *testing.T) {
	f := newCaptureIdentityFixture(t)
	batch, first, group, pages := seedWaitingUploadGroup(t, f, 2)
	before := f.facts(t)
	// 模拟人工操作先取得答卷或页面行锁。解码已持有批次锁，不能再等这些行。
	for _, table := range []string{"submission", "submission_page", "capture_page"} {
		t.Run(table, func(t *testing.T) {
			tx, err := f.db.BeginTx(f.ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			var locked string
			if err = tx.QueryRowContext(f.ctx, "SELECT id::text FROM "+table+" WHERE tenant_id=$1 FOR UPDATE", f.tenant).Scan(&locked); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
			defer cancel()
			if _, err = f.store.ApplyFileResult(ctx, f.tenant, first, pages[:1]); !errors.Is(err, ErrConflict) || f.facts(t) != before {
				t.Fatalf("locked row %s did not return a retryable conflict and roll back: %v", locked, err)
			}
		})
	}
	if _, err := f.store.ApplyFileResult(f.ctx, f.tenant, first, pages[:1]); err != nil {
		t.Fatalf("retry after releasing source locks: %v", err)
	}
	assertCompletedUploadGroup(t, f, batch, group, pages)
}

func uploadGroupSecondPageBarcode(t *testing.T, f captureIdentityFixture) []BarcodeObservation {
	t.Helper()
	sheet := issuePostgresSheetForReprint(t, f)
	return []BarcodeObservation{{Format: "QR", Text: sheet.Pages[1].Value, Polygon: []map[string]int{
		{"x": 0, "y": 0}, {"x": 10, "y": 0}, {"x": 10, "y": 10}, {"x": 0, "y": 10},
	}}}
}

func TestPostgresCaptureUploadGroupKeepsMixedBarcodeIdentity(t *testing.T) {
	f := newCaptureIdentityFixture(t)
	batch, first, _, pages := seedWaitingUploadGroup(t, f, 2)
	// 上传第一页是受控卷的第 2 页，另一张无条码。保留条码正式页号和任务上传顺序，无条码页单独复核。
	pages[0].Barcodes = uploadGroupSecondPageBarcode(t, f)
	if _, err := f.store.ApplyFileResult(f.ctx, f.tenant, first, pages[:1]); err != nil {
		t.Fatal(err)
	}
	var matched, owners int
	err := f.db.QueryRowContext(f.ctx, `SELECT count(*),count(DISTINCT s.id)
 FROM capture_page cp JOIN submission s ON s.tenant_id=cp.tenant_id AND s.id=cp.submission_id
 JOIN submission_page sp ON sp.tenant_id=s.tenant_id AND sp.submission_id=s.id AND sp.id=cp.submission_page_id
 JOIN submission_page_quality_run r ON r.tenant_id=s.tenant_id AND r.submission_id=s.id AND r.submission_page_id=sp.id
 JOIN agent_worker_task t ON t.tenant_id=r.tenant_id AND t.source_type='image_quality_run' AND t.source_id=r.id
 WHERE cp.tenant_id=$1 AND cp.capture_batch_id=$2 AND s.student_id=$3 AND s.identity_status='matched' AND s.deleted_at IS NULL
 AND cp.page_identity->>'grouping_status'='complete' AND t.payload->>'submission_id'=s.id::text AND t.payload->>'capture_page_id'=cp.id::text
 AND ((cp.capture_file_id=$4 AND sp.page_no=2 AND cp.assigned_page_no=2 AND cp.status='quality_checking'
       AND cp.page_identity->>'barcode_status'='verified' AND t.payload->>'page_no'='1')
   OR (cp.capture_file_id<>$4 AND sp.page_no=1000002 AND cp.status='needs_review'
       AND cp.page_identity->>'barcode_conflict_code'='unbound_page_in_controlled_sheet' AND t.payload->>'page_no'='2'))`,
		f.tenant, batch, f.student, first).Scan(&matched, &owners)
	if err != nil || matched != 2 || owners != 1 {
		t.Fatalf("mixed group pages=%d owners=%d err=%v", matched, owners, err)
	}
}

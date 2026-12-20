package capture

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func issuePostgresSheetForReprint(t *testing.T, f captureIdentityFixture) IssuedStudentBarcodeSet {
	t.Helper()
	for _, table := range []string{"file_asset", "exam_paper", "answer_sheet_print_batch", "answer_sheet_print_sheet", "answer_sheet_print_page"} {
		f.exec(t, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)")
	}
	keyring, _ := captureBarcodeFixture()
	objects := files.NewMemoryObjectStorage()
	f.store.barcodeKeyring, f.store.printObjects = keyring, objects
	background := samplePrintBackground(t)
	sourceHash := fmt.Sprintf("%x", sha256.Sum256(background.payload))
	if err := objects.Put(f.ctx, "fixture", "answer-sheet.pdf", bytes.NewReader(background.payload), int64(len(background.payload)), "application/pdf"); err != nil {
		t.Fatal(err)
	}
	asset, paper, template := uuid.NewString(), uuid.NewString(), uuid.NewString()
	f.exec(t, `INSERT INTO file_asset(id,tenant_id,exam_id,owner_type,owner_id,original_name,content_type,size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by)
VALUES($1,$2,$3,'exam',$3,'answer-sheet.pdf','application/pdf',$4,$5,'fixture','answer-sheet.pdf','private',$6)`, asset, f.tenant, f.exam, len(background.payload), sourceHash, f.actor)
	f.exec(t, `INSERT INTO exam_paper(id,tenant_id,exam_id,file_asset_id,version_no,status,purpose,uploaded_by)
VALUES($1,$2,$3,$4,1,'uploaded','answer_sheet',$5)`, paper, f.tenant, f.exam, asset, f.actor)
	f.exec(t, `INSERT INTO answer_sheet_template(id,tenant_id,exam_id,exam_paper_id,version_no,name,status,page_count,layout,content_hash,created_by)
VALUES($1,$2,$3,$4,1,'Synthetic answer sheet','locked',2,'{"pages":[{"page_no":1,"width":420,"height":594},{"page_no":2,"width":380,"height":340}]}',$5,$6)`, template, f.tenant, f.exam, paper, strings.Repeat("a", 64), f.actor)
	input := IssueStudentBarcodesInput{StudentIDs: []string{f.student}, IdempotencyKey: "issue-original", QRLayout: &StudentPrintLayout{
		SourceSHA256: sourceHash,
		Pages: []StudentPrintQRPage{
			{PageNo: 1, X: .03, Y: .70, Width: .24, Height: .27},
			{PageNo: 2, X: .03, Y: .70, Width: .24, Height: .27},
		},
	}}
	issued, err := f.store.IssueStudentBarcodes(f.ctx, f.tenant, template, f.actor, input)
	if err != nil || len(issued.Students) != 1 || len(issued.Students[0].Pages) != 2 {
		t.Fatalf("issue original student sheet: %+v, %v", issued, err)
	}
	return issued.Students[0]
}

func TestPostgresStudentSheetReprintRollsBackWhenCaptureAggregationFails(t *testing.T) {
	f := newCaptureIdentityFixture(t)
	original := issuePostgresSheetForReprint(t, f)
	batch, file := f.batchAndFile(t)
	submission := f.submission(t, f.student, 1)
	page := f.page(t, batch, file, submission, 1)
	f.exec(t, `UPDATE answer_sheet_print_sheet SET status='observed',first_observed_at=now(),last_observed_at=now() WHERE id=$1`, original.SheetSerial)
	f.exec(t, `UPDATE capture_page SET sheet_serial=$2,page_identity='{"barcode_status":"verified"}' WHERE id=$1`, page, original.SheetSerial)

	before := f.facts(t)
	// 在替代品入账、旧序列撤销和扫描页转人工后，让最后的批次汇总失败，检查这些变更是否一起回滚。
	f.exec(t, `CREATE FUNCTION reject_reprint_aggregation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.status <> 'needs_review'
  OR NOT EXISTS(SELECT 1 FROM answer_sheet_print_sheet replacement JOIN answer_sheet_print_sheet original ON original.id=replacement.supersedes_sheet_id WHERE original.status='revoked')
  OR NOT EXISTS(SELECT 1 FROM capture_page WHERE page_identity->>'barcode_conflict_code'='sheet_revoked') THEN
  RAISE EXCEPTION 'reprint aggregation reached before applying sheet and page changes';
 END IF;
 RAISE EXCEPTION 'synthetic reprint aggregation failure';
END $$`)
	f.exec(t, `CREATE TRIGGER reject_reprint_aggregation BEFORE UPDATE ON capture_batch FOR EACH ROW EXECUTE FUNCTION reject_reprint_aggregation()`)
	input := ReprintStudentSheetInput{Reason: "纸张损坏", IdempotencyKey: "reprint-observed"}
	_, err := f.store.ReprintStudentSheet(f.ctx, f.tenant, original.SheetSerial, f.actor, input)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Message != "synthetic reprint aggregation failure" {
		t.Fatalf("expected late aggregation failure, got %v", err)
	}
	var originalStatus string
	var reprints, printPages int
	err = f.db.QueryRowContext(f.ctx, `SELECT status,
 (SELECT count(*) FROM answer_sheet_print_batch WHERE operation='reprint'),
 (SELECT count(*) FROM answer_sheet_print_page)
 FROM answer_sheet_print_sheet WHERE id=$1`, original.SheetSerial).Scan(&originalStatus, &reprints, &printPages)
	if err != nil || originalStatus != "observed" || reprints != 0 || printPages != len(original.Pages) || f.facts(t) != before {
		t.Fatalf("failed reprint left partial changes: old status=%q, reprints=%d, print pages=%d, err=%v", originalStatus, reprints, printPages, err)
	}

	f.exec(t, `DROP TRIGGER reject_reprint_aggregation ON capture_batch`)
	accepted, err := f.store.ReprintStudentSheet(f.ctx, f.tenant, original.SheetSerial, f.actor, input)
	if err != nil || len(accepted.Students) != 1 || accepted.Students[0].SheetSerial == original.SheetSerial || len(accepted.Students[0].Pages) != len(original.Pages) {
		t.Fatalf("same command did not recover after rollback: %+v, %v", accepted, err)
	}
	replay, err := f.store.ReprintStudentSheet(f.ctx, f.tenant, original.SheetSerial, f.actor, input)
	if err != nil || !reflect.DeepEqual(accepted, replay) {
		t.Fatalf("committed reprint did not replay its original barcodes: %+v, %v", replay, err)
	}
	var pageStatus, pageConflict, identityStatus, batchStatus string
	err = f.db.QueryRowContext(f.ctx, `SELECT sh.status,pg.status,pg.page_identity->>'barcode_conflict_code',s.identity_status,b.status
 FROM answer_sheet_print_sheet sh,capture_page pg,submission s,capture_batch b
 WHERE sh.id=$1 AND pg.id=$2 AND pg.submission_id=s.id AND pg.capture_batch_id=b.id`, original.SheetSerial, page).
		Scan(&originalStatus, &pageStatus, &pageConflict, &identityStatus, &batchStatus)
	if err != nil || originalStatus != "revoked" || pageStatus != "needs_review" || pageConflict != "sheet_revoked" || identityStatus != "conflict" || batchStatus != "needs_review" {
		t.Fatalf("old sheet still affects accepted capture: sheet=%q, page=%q/%q, identity=%q, batch=%q, err=%v", originalStatus, pageStatus, pageConflict, identityStatus, batchStatus, err)
	}
}

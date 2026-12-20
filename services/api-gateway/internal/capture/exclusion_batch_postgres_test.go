package capture

import (
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestPostgresCaptureUploadGroupExclusionHasConstantStatementCount(t *testing.T) {
	for _, files := range []int{2, 32} {
		t.Run(fmt.Sprintf("files=%d", files), func(t *testing.T) {
			f := newCaptureIdentityFixture(t)
			seedCaptureMoveDependencies(t, f)
			batch, otherFile := f.batchAndFile(t)
			otherSubmission := f.submission(t, "", 1)
			f.page(t, batch, otherFile, otherSubmission, 1)
			submission := f.submission(t, f.student, files+1)
			group := uuid.NewString()
			var selectedFile string
			for n := 1; n <= files; n++ {
				file := uuid.NewString()
				if n == 1 {
					selectedFile = file
				}
				f.exec(t, `INSERT INTO capture_file(id,tenant_id,capture_batch_id,file_asset_id,original_name,content_type,
sha256,byte_size,page_count,idempotency_key,uploaded_by,status,upload_group_id,upload_group_file_count,upload_group_file_index,pages_per_student)
VALUES($1,$2,$3,$4,'synthetic.png','image/png',$5,64,1,$1::uuid::text,$6,'completed',$7,$8,$9,2)`,
					file, f.tenant, batch, uuid.NewString(), fmt.Sprintf("%064x", n), f.actor, group, files, n)
				page := f.page(t, batch, file, submission, n+1)
				f.exec(t, `INSERT INTO answer_segment(tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status)
SELECT tenant_id,submission_id,submission_page_id,$3,$4,'{}','configured_answer_area','accepted'
FROM capture_page WHERE tenant_id=$1 AND id=$2`, f.tenant, page, uuid.NewString(), fmt.Sprint(n))
			}
			// 同一答卷还有其它来源的有效页。整组排除只应收回这批文件贡献的页面。
			f.page(t, batch, otherFile, submission, files+2)
			input := ExcludeFileInput{Reason: "核对后排除本次误传的分组"}
			if files == 2 {
				assertCaptureExclusionAuditFailureRollsBack(t, f, selectedFile, input)
			}

			store, trace := traceCaptureMoveStatements(t, f)
			out, err := store.ExcludeFile(f.ctx, f.tenant, selectedFile, f.actor, input)
			if err != nil || out.ID != batch || out.FileCount != 1 || out.PageCount != 2 || out.SubmissionCount != 2 {
				t.Fatalf("group exclusion changed surviving material: batch=%+v err=%v", out, err)
			}
			if !trace.committed || trace.statements != 20 {
				t.Fatalf("exclusion of %d files used %d statements (committed=%t), want 20", files, trace.statements, trace.committed)
			}
			t.Logf("excluding %d files and their pages used %d SQL statements before commit", files, trace.statements)
			var retiredFiles, retiredPages, liveSegments, retainedPageCount, audits int
			err = f.db.QueryRowContext(f.ctx, `SELECT
 (SELECT count(*) FROM capture_file WHERE tenant_id=$1 AND upload_group_id=$2 AND deleted_at IS NOT NULL AND excluded_by=$5 AND exclusion_reason=$6),
 (SELECT count(*) FROM capture_page p JOIN capture_file f ON f.tenant_id=p.tenant_id AND f.id=p.capture_file_id
  JOIN submission_page sp ON sp.tenant_id=p.tenant_id AND sp.id=p.submission_page_id
  WHERE p.tenant_id=$1 AND f.upload_group_id=$2 AND p.status='deleted' AND p.revision=2 AND sp.deleted_at IS NOT NULL),
 (SELECT count(*) FROM answer_segment WHERE tenant_id=$1 AND submission_id=$3 AND deleted_at IS NULL),
 (SELECT actual_page_count FROM submission WHERE tenant_id=$1 AND id=$3 AND deleted_at IS NULL),
 (SELECT count(*) FROM capture_operation WHERE tenant_id=$1 AND capture_batch_id=$4 AND operation='delete' AND target_type='capture_file')`,
				f.tenant, group, submission, batch, f.actor, input.Reason).Scan(&retiredFiles, &retiredPages, &liveSegments, &retainedPageCount, &audits)
			if err != nil || retiredFiles != files || retiredPages != files || liveSegments != 0 || retainedPageCount != 1 || audits != 1 {
				t.Fatalf("exclusion facts: files=%d pages=%d segments=%d retained=%d audits=%d err=%v",
					retiredFiles, retiredPages, liveSegments, retainedPageCount, audits, err)
			}
		})
	}
}

func assertCaptureExclusionAuditFailureRollsBack(t *testing.T, f captureIdentityFixture, file string, input ExcludeFileInput) {
	t.Helper()
	// 让操作台账晚于组写入失败，校验文件、页面、队列投影与收卷修订一起回滚。
	f.exec(t, `CREATE FUNCTION reject_capture_group_exclusion_audit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NOT EXISTS(SELECT 1 FROM capture_file WHERE tenant_id=NEW.tenant_id AND id=NEW.target_id AND deleted_at IS NOT NULL) THEN
  RAISE EXCEPTION 'capture group still active';
 END IF;
 RAISE EXCEPTION 'synthetic group exclusion audit failure';
END $$;
CREATE TRIGGER reject_capture_group_exclusion_audit BEFORE INSERT ON capture_operation
FOR EACH ROW EXECUTE FUNCTION reject_capture_group_exclusion_audit()`)
	before := f.facts(t)
	_, err := f.store.ExcludeFile(f.ctx, f.tenant, file, f.actor, input)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Message != "synthetic group exclusion audit failure" || f.facts(t) != before {
		t.Fatalf("late audit failure changed capture facts: %v", err)
	}
	var retired int
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM answer_segment WHERE tenant_id=$1 AND deleted_at IS NOT NULL`, f.tenant).Scan(&retired); err != nil || retired != 0 {
		t.Fatalf("late audit failure retired answer segments: %d err=%v", retired, err)
	}
	f.exec(t, `DROP TRIGGER reject_capture_group_exclusion_audit ON capture_operation`)
}

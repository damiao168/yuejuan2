package capture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

type captureMoveStatementCount struct {
	statements  int
	committed   bool
	afterCommit int
	rosterReads int
}

func (c *captureMoveStatementCount) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	statement := strings.TrimSpace(strings.ToLower(data.SQL))
	switch statement {
	case "commit":
		c.committed = true
	case "begin", "rollback":
	default:
		if c.committed {
			c.afterCommit++
		} else {
			c.statements++
		}
	}
	if strings.Contains(statement, "from exam_candidate_snapshot") {
		c.rosterReads++
	}
	return ctx
}

func (*captureMoveStatementCount) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPostgresCaptureSplitAndMergeBatchPageMoves(t *testing.T) {
	for _, pages := range []int{2, 32} {
		t.Run(fmt.Sprintf("pages=%d", pages), func(t *testing.T) {
			f := newCaptureIdentityFixture(t)
			seedCaptureMoveDependencies(t, f)
			batch, file := f.batchAndFile(t)
			source := f.submission(t, f.student, pages+1)
			f.page(t, batch, file, source, 1)
			pageIDs, oldIDs := seedMovableCapturePages(t, f, batch, file, source, pages)
			store, trace := traceCaptureMoveStatements(t, f)
			slices.Reverse(pageIDs)
			split := SplitSubmissionInput{SubmissionID: source, PageIDs: pageIDs, Reason: "separate misplaced scans"}
			if legacy, err := store.SplitSubmission(f.ctx, f.tenant, batch, f.actor, split); err != nil || legacy.View != "" || len(legacy.Candidates) != 1 || len(legacy.Submissions) != 2 {
				t.Fatalf("legacy split matching queue: %+v err=%v", legacy, err)
			}
			assertCaptureMoveBudget(t, "split", pages, trace)
			target := movedCaptureSubmission(t, f, source)
			assertMovedCaptureFacts(t, f, target, pageIDs, oldIDs, 2, 1)
			assertCaptureIdentityReset(t, f, source, 1, false)
			assertCaptureIdentityReset(t, f, target, pages, false)

			*trace = captureMoveStatementCount{}
			if _, err := store.MergeSubmissions(f.ctx, f.tenant, batch, f.actor, MergeSubmissionsInput{
				SourceSubmissionID: target, TargetSubmissionID: source, Reason: "combine verified scans",
			}); err != nil {
				t.Fatal(err)
			}
			assertCaptureMoveBudget(t, "merge", pages, trace)
			assertMovedCaptureFacts(t, f, source, pageIDs, oldIDs, 3, 0)
			assertCaptureIdentityReset(t, f, source, pages+1, false)
			assertCaptureIdentityReset(t, f, target, 0, true)
		})
	}
}

func TestPostgresCaptureSplitRollsBackInvalidSelectionAndLateAudit(t *testing.T) {
	f := newCaptureIdentityFixture(t)
	seedCaptureMoveDependencies(t, f)
	batch, file := f.batchAndFile(t)
	source := f.submission(t, f.student, 3)
	f.page(t, batch, file, source, 1)
	pages, oldPages := seedMovableCapturePages(t, f, batch, file, source, 2)
	otherBatch, otherFile := f.batchAndFile(t)
	other := f.page(t, otherBatch, otherFile, f.submission(t, "", 1), 1)
	before := f.facts(t)
	for _, ids := range [][]string{{pages[0], strings.ToUpper(pages[0])}, {pages[0], other}} {
		input := SplitSubmissionInput{SubmissionID: source, PageIDs: ids, Reason: "validate source pages"}
		if _, err := f.store.SplitSubmission(f.ctx, f.tenant, batch, f.actor, input); !errors.Is(err, ErrNotFound) {
			t.Fatalf("invalid selection should be rejected: %v", err)
		}
		if f.facts(t) != before {
			t.Fatal("invalid selection wrote capture facts")
		}
	}
	// 让操作审计在移动完成后拒绝写入，核对历史页、收卷版本和配准证据随事务回滚。
	f.exec(t, `
CREATE FUNCTION reject_capture_split_audit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM capture_page WHERE tenant_id=NEW.tenant_id AND submission_id=(NEW.after_state->>'new_submission_id')::uuid) THEN
  RAISE EXCEPTION 'split pages not yet moved';
 END IF;
 RAISE EXCEPTION 'synthetic split audit failure';
END $$;
CREATE TRIGGER reject_capture_split_audit BEFORE INSERT ON capture_operation FOR EACH ROW EXECUTE FUNCTION reject_capture_split_audit()
`)
	_, err := f.store.SplitSubmission(f.ctx, f.tenant, batch, f.actor, SplitSubmissionInput{SubmissionID: source, PageIDs: pages, Reason: "reviewed original scans"})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Message != "synthetic split audit failure" || f.facts(t) != before {
		t.Fatalf("split failed to roll back before auditing: %v", err)
	}
	var changed int
	if err := f.db.QueryRowContext(f.ctx, `
SELECT (SELECT count(*) FROM page_registration_run WHERE tenant_id=$1 AND submission_page_id=ANY($2::uuid[]) AND processing_status<>'completed')
     + (SELECT count(*) FROM answer_segment WHERE tenant_id=$1 AND submission_page_id=ANY($2::uuid[]) AND processing_status<>'completed')
`, f.tenant, oldPages).Scan(&changed); err != nil || changed != 0 {
		t.Fatalf("split rollback left invalidated evidence: %d, %v", changed, err)
	}
}

func TestPostgresCaptureSplitPreservesRepeatedHistoricalPageReferences(t *testing.T) {
	f := newCaptureIdentityFixture(t)
	seedCaptureMoveDependencies(t, f)
	batch, file := f.batchAndFile(t)
	source := f.submission(t, "", 3)
	f.page(t, batch, file, source, 1)
	pages, oldPages := seedMovableCapturePages(t, f, batch, file, source, 2)
	f.exec(t, `UPDATE capture_page SET submission_page_id=$2 WHERE id=$1`, pages[1], oldPages[0])
	f.exec(t, `UPDATE submission_page SET deleted_at=now() WHERE id=$1`, oldPages[1])
	// 记录旧页软删除触发次数。同一旧页被两个采集页引用时，两个新页各有自己的 ID。
	f.exec(t, `
CREATE TABLE capture_retired_page_log (page_id uuid NOT NULL);
CREATE FUNCTION record_retired_capture_page() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO capture_retired_page_log VALUES (NEW.id);
 RETURN NEW;
END $$;
CREATE TRIGGER record_retired_capture_page AFTER UPDATE OF deleted_at ON submission_page
FOR EACH ROW EXECUTE FUNCTION record_retired_capture_page()
`)
	if _, err := f.store.SplitSubmission(f.ctx, f.tenant, batch, f.actor, SplitSubmissionInput{
		SubmissionID: source, PageIDs: pages, Reason: "preserve historical duplicate references",
	}); err != nil {
		t.Fatal(err)
	}
	target := movedCaptureSubmission(t, f, source)
	var cloned, retired int
	if err := f.db.QueryRowContext(f.ctx, `
SELECT (SELECT count(DISTINCT p.submission_page_id) FROM capture_page p JOIN submission_page sp ON sp.id=p.submission_page_id
        WHERE p.tenant_id=$1 AND p.submission_id=$2 AND sp.deleted_at IS NULL),
       (SELECT count(*) FROM capture_retired_page_log WHERE page_id=$3)
`, f.tenant, target, oldPages[0]).Scan(&cloned, &retired); err != nil || cloned != 2 || retired != 2 {
		t.Fatalf("shared history: cloned=%d retired=%d error=%v", cloned, retired, err)
	}
}

func traceCaptureMoveStatements(t *testing.T, f captureIdentityFixture) (*PostgresStore, *captureMoveStatementCount) {
	t.Helper()
	cfg, err := pgx.ParseConfig(os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	var schema string
	if err := f.db.QueryRowContext(f.ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams["search_path"] = pgx.Identifier{schema}.Sanitize() + ",public"
	trace := &captureMoveStatementCount{}
	cfg.Tracer = trace
	database := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = database.Close() })
	return NewPostgresStore(database), trace
}

func assertCaptureMoveBudget(t *testing.T, operation string, pages int, trace *captureMoveStatementCount) {
	t.Helper()
	// 提交后的匹配队列读取单独计量。这里只量拆合事务中的客户端 SQL。
	if !trace.committed || trace.statements != 19 {
		t.Fatalf("%s of %d pages used %d statements with committed=%t", operation, pages, trace.statements, trace.committed)
	}
	t.Logf("%s of %d pages used %d SQL statements before commit", operation, pages, trace.statements)
}

func seedCaptureMoveDependencies(t *testing.T, f captureIdentityFixture) {
	t.Helper()
	f.exec(t, `CREATE TABLE answer_segment (LIKE public.answer_segment INCLUDING ALL)`)
	f.exec(t, `ALTER TABLE capture_page ADD FOREIGN KEY (tenant_id, submission_page_id) REFERENCES submission_page(tenant_id,id)`)
}

func seedMovableCapturePages(t *testing.T, f captureIdentityFixture, batch, file, submission string, count int) (pages, oldPages []string) {
	t.Helper()
	hash := strings.Repeat("a", 64)
	for i := 0; i < count; i++ {
		page := f.page(t, batch, file, submission, i+2)
		var old string
		if err := f.db.QueryRowContext(f.ctx, `SELECT submission_page_id::text FROM capture_page WHERE id=$1`, page).Scan(&old); err != nil {
			t.Fatal(err)
		}
		run := uuid.NewString()
		f.exec(t, `
INSERT INTO page_registration_run(id,tenant_id,capture_page_id,submission_page_id,source_file_asset_id,source_sha256,
  template_id,template_content_hash,page_no,profile_version,processing_status,match_status)
VALUES($1,$2,$3,$4,$5,$6,$7,$6,$8,'fixture','completed','needs_review')
`, run, f.tenant, page, old, uuid.NewString(), hash, uuid.NewString(), i+2)
		f.exec(t, `
INSERT INTO answer_segment(tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status,registration_run_id,processing_status)
VALUES($1,$2,$3,$4,$5,'{"x":0.1,"y":0.2,"width":0.3,"height":0.4}','configured_answer_area','accepted',$6,'completed')
`, f.tenant, submission, old, uuid.NewString(), fmt.Sprint(i+2), run)
		pages, oldPages = append(pages, page), append(oldPages, old)
	}
	return pages, oldPages
}

func movedCaptureSubmission(t *testing.T, f captureIdentityFixture, source string) string {
	t.Helper()
	var target string
	if err := f.db.QueryRowContext(f.ctx, `
SELECT after_state->>'new_submission_id' FROM capture_operation WHERE tenant_id=$1 AND target_id=$2 AND operation='split'
`, f.tenant, source).Scan(&target); err != nil {
		t.Fatal(err)
	}
	return target
}

func assertMovedCaptureFacts(t *testing.T, f captureIdentityFixture, target string, pages, oldPages []string, revision, sequenceOffset int) {
	t.Helper()
	var moved, history, runs, segments int
	err := f.db.QueryRowContext(f.ctx, `
SELECT
 (SELECT count(*) FROM capture_page p JOIN submission_page sp ON sp.tenant_id=p.tenant_id AND sp.id=p.submission_page_id
  WHERE p.tenant_id=$1 AND p.id=ANY($2::uuid[]) AND p.submission_id=$3 AND p.revision=$5
    AND p.status='needs_review' AND p.assigned_page_no=p.sequence_no-$6 AND sp.submission_id=$3
    AND sp.page_no=p.assigned_page_no AND sp.file_asset_id=p.decoded_file_asset_id
    AND sp.status='uploaded' AND sp.quality_status='unchecked' AND sp.deleted_at IS NULL),
 (SELECT count(*) FROM submission_page WHERE tenant_id=$1 AND id=ANY($4::uuid[]) AND deleted_at IS NOT NULL AND page_no>2000000),
 (SELECT count(*) FROM page_registration_run WHERE tenant_id=$1 AND capture_page_id=ANY($2::uuid[]) AND processing_status='invalidated'),
 (SELECT count(*) FROM answer_segment WHERE tenant_id=$1 AND submission_page_id=ANY($4::uuid[]) AND processing_status='invalidated' AND status='needs_manual_review')
`, f.tenant, pages, target, oldPages, revision, sequenceOffset).Scan(&moved, &history, &runs, &segments)
	if err != nil || moved != len(pages) || history != len(pages) || runs != len(pages) || segments != len(pages) {
		t.Fatalf("move facts incomplete: pages=%d history=%d runs=%d segments=%d error=%v", moved, history, runs, segments, err)
	}
}

func assertCaptureIdentityReset(t *testing.T, f captureIdentityFixture, id string, count int, deleted bool) {
	t.Helper()
	var matches bool
	if err := f.db.QueryRowContext(f.ctx, `
SELECT identity_status='unassigned' AND student_id IS NULL AND candidate_no IS NULL
  AND actual_page_count=$3 AND (deleted_at IS NOT NULL)=$4
FROM submission WHERE tenant_id=$1 AND id=$2
`, f.tenant, id, count, deleted).Scan(&matches); err != nil || !matches {
		t.Fatalf("submission %s counts or identity did not reset: %v", id, err)
	}
}

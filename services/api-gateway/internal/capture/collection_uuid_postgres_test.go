package capture_test

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/ocr"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
	"edugrade-enterprise/services/api-gateway/internal/segment"
	"edugrade-enterprise/services/api-gateway/internal/submission"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// 同一批次中时间相同的记录只能按 ID 续页。临时表沿用迁移后的列类型，不带外键和行级策略。
func TestPostgresCaptureSubmissionAndOCRUUIDBoundaries(t *testing.T) {
	dsn := os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires migrated YUEJUAN_BINDING_TEST_DATABASE_URL")
	}
	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	ctx := t.Context()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"capture_batch", "submission", "ocr_task", "answer_segment", "submission_page", "page_registration_run", "page_registration_correction"} {
		exec("CREATE TEMP TABLE " + table + " AS TABLE public." + table + " WITH NO DATA")
	}
	const tenant = "00000000-0000-4000-8000-000000000001"
	const exam = "00000000-0000-4000-8000-000000000002"
	const low = "10000000-0000-4000-8000-000000000001"
	const high = "20000000-0000-4000-8000-000000000001"
	const other = "30000000-0000-4000-8000-000000000001"
	at := time.Date(2026, 11, 1, 8, 30, 0, 0, time.UTC)
	for _, id := range []string{low, high, other} {
		owner := tenant
		if id == other {
			owner = other
		}
		exec(`INSERT INTO capture_batch(id,tenant_id,exam_id,name,source_type,status,revision,operator_id,file_count,page_count,submission_count,normal_count,review_count,failed_count,created_at,purpose)
            VALUES($1,$2,$3,'fixture','upload','pending',1,$2,0,0,0,0,0,0,$4,'exam')`, id, owner, exam, at)
		exec(`INSERT INTO submission(id,tenant_id,exam_id,source_type,status,expected_page_count,actual_page_count,quality_status,quality_issues,collected_by,revision,created_at)
            VALUES($1,$2,$3,'upload','pages_uploaded',1,1,'unchecked','[]',$2,1,$4)`, id, owner, exam, at)
		exec(`INSERT INTO ocr_task(id,tenant_id,submission_id,status,engine,engine_version,attempt_count,min_confidence,result_count,requires_human_review,requested_by,created_at)
            VALUES($1,$2,$3,'pending','managed','1',0,0,0,false,$2,$4)`, id, owner, low, at)
	}
	batches := capture.NewPostgresStore(conn)
	scripts := submission.NewPostgresStore(conn)
	tasks := ocr.NewPostgresStore(conn)
	for _, tc := range []struct {
		cursor string
		time   time.Time
		want   string
	}{
		{"", time.Time{}, high}, {high, at, low},
	} {
		b, err := batches.ListBatches(ctx, tenant, exam, capture.BatchListFilter{Limit: 1, CursorID: tc.cursor, CursorCreatedAt: tc.time})
		if err != nil || len(b) != 1 || b[0].ID != tc.want {
			t.Fatalf("capture cursor %q: %+v err=%v", tc.cursor, b, err)
		}
		s, err := scripts.ListByExam(ctx, tenant, exam, submission.ListFilter{Limit: 1, CursorID: tc.cursor, CursorCreatedAt: tc.time})
		if err != nil || len(s) != 1 || s[0].ID != tc.want {
			t.Fatalf("submission cursor %q: %+v err=%v", tc.cursor, s, err)
		}
		o, err := tasks.ListBySubmission(ctx, tenant, low, ocr.TaskListFilter{Limit: 1, CursorID: tc.cursor, CursorCreatedAt: tc.time})
		if err != nil || len(o) != 1 || o[0].ID != tc.want {
			t.Fatalf("OCR cursor %q: %+v err=%v", tc.cursor, o, err)
		}
	}
	alt := strings.ReplaceAll(high, "-", "")
	if _, err := batches.ListBatches(ctx, tenant, exam, capture.BatchListFilter{CursorID: alt, CursorCreatedAt: at}); !errors.Is(err, pagination.ErrInvalidCursor) {
		t.Fatalf("batch: %v", err)
	}
	if _, err := scripts.ListByExam(ctx, tenant, exam, submission.ListFilter{CursorID: alt, CursorCreatedAt: at}); !errors.Is(err, pagination.ErrInvalidCursor) {
		t.Fatalf("submission: %v", err)
	}
	if _, err := tasks.ListBySubmission(ctx, tenant, low, ocr.TaskListFilter{CursorID: alt, CursorCreatedAt: at}); !errors.Is(err, pagination.ErrInvalidCursor) {
		t.Fatalf("OCR: %v", err)
	}

	exec(`INSERT INTO submission_page(id,tenant_id,submission_id,file_asset_id,page_no,status,quality_status,quality_override,quality_issues,created_at)
        VALUES($1,$2,$3,$1,1,'uploaded','unchecked','{}','[]',$4)`, high, tenant, low, at)
	input := submission.ApplyPageQualityInput{SubmissionID: low, PageID: alt, QualityStatus: "passed", QualityIssues: []submission.QualityIssue{}}
	if _, err := scripts.ApplyPageQualityResult(ctx, tenant, input); !errors.Is(err, submission.ErrNotFound) {
		t.Fatalf("unmatched page: %v", err)
	}
	var state string
	if err := conn.QueryRowContext(ctx, "SELECT quality_status FROM submission_page WHERE id=$1", high).Scan(&state); err != nil || state != "unchecked" {
		t.Fatalf("page changed: %q err=%v", state, err)
	}
	input.PageID = high
	if page, err := scripts.ApplyPageQualityResult(ctx, tenant, input); err != nil || page.QualityStatus != "passed" {
		t.Fatalf("page: %+v err=%v", page, err)
	}
	exec(`INSERT INTO answer_segment(id,tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status,processing_status,created_at)
        VALUES($1,$2,$3,$1,$1,'1','[0,0,1,1]','manual','accepted','ready',$4)`, high, tenant, low, at)
	segments := segment.NewPostgresStore(conn)
	notes := "checked"
	if _, err := segments.Update(ctx, tenant, alt, tenant, segment.UpdateSegmentInput{ReviewNotes: &notes}); !errors.Is(err, segment.ErrNotFound) {
		t.Fatalf("noncanonical segment: %v", err)
	}
	if updated, err := segments.Update(ctx, tenant, high, tenant, segment.UpdateSegmentInput{ReviewNotes: &notes}); err != nil || updated.ReviewNotes != notes {
		t.Fatalf("segment: %+v err=%v", updated, err)
	}
	for _, id := range []string{alt, other} {
		if _, err := segments.GetEvidenceForQuestion(ctx, tenant, high, id); !errors.Is(err, segment.ErrNotFound) {
			t.Fatalf("unexpected question match %q: %v", id, err)
		}
	}
	if ev, err := segments.GetEvidenceForQuestion(ctx, tenant, high, high); err != nil || ev.QuestionID != high || ev.SubmissionID != low {
		t.Fatalf("evidence: %+v err=%v", ev, err)
	}
}

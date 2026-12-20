package main

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresSimulationConfiguredSegments(t *testing.T) {
	dsn := os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("YUEJUAN_BINDING_TEST_DATABASE_URL requires an isolated migrated PostgreSQL test database")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	admin := stdlib.OpenDB(*cfg)
	defer admin.Close()
	schema := "simulation_segments_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		if _, err := admin.ExecContext(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	exec := func(t *testing.T, query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// 复用已迁移表的列类型、约束和索引。合成答卷只写入本测试的随机 schema。
	for _, table := range []string{"submission", "submission_page", "question", "answer_segment"} {
		exec(t, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)")
	}
	tenant, exam, actor := uuid.NewString(), uuid.NewString(), uuid.NewString()
	q1, q17 := uuid.NewString(), uuid.NewString()
	exec(t, `INSERT INTO question(id,tenant_id,exam_id,question_no,question_type,score,sort_order,status,answer_area)
VALUES($1,$3,$4,'Q1','single_choice',2,1,'active','{"page":1,"x":0.1,"y":0.2,"width":0.3,"height":0.4}'),
      ($2,$3,$4,'Q17','short_answer',2,2,'active','{"page":2,"x":0.2,"y":0.3,"width":0.3,"height":0.4}')`, q1, q17, tenant, exam)
	fixture := func(t *testing.T, candidateNo string) candidateImport {
		t.Helper()
		submissionID := uuid.NewString()
		exec(t, `INSERT INTO submission(id,tenant_id,exam_id,candidate_no,source_type,status,quality_status,collected_by,revision)
VALUES($1,$2,$3,$4,'scanner_upload','ready_for_ocr','passed',$5,8)`, submissionID, tenant, exam, candidateNo, actor)
		pages := make([]pageRecord, 2)
		for i := range pages {
			pageID, assetID := uuid.NewString(), uuid.NewString()
			exec(t, `INSERT INTO submission_page(id,tenant_id,submission_id,file_asset_id,page_no,status)
VALUES($1,$2,$3,$4,$5,'uploaded')`, pageID, tenant, submissionID, assetID, i+1)
			pages[i] = pageRecord{ID: pageID, PageNo: i + 1, FileAsset: map[string]any{"id": assetID}}
		}
		return candidateImport{
			db: db, examID: exam, submissionID: submissionID, pages: pages,
			users: importUsers{tenantID: tenant, adminID: actor}, candidate: candidateDef{CandidateNo: candidateNo, Synthetic: true},
			data:      dataset{Questions: []questionDef{{QuestionNo: "Q1"}, {QuestionNo: "Q17"}}},
			questions: importQuestionBindings{questionIDs: map[string]string{"Q1": q1, "Q17": q17}},
		}
	}
	countSegments := func(t *testing.T, run candidateImport) int {
		t.Helper()
		var count int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM answer_segment WHERE tenant_id=$1 AND submission_id=$2`, tenant, run.submissionID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	t.Run("writes_and_replays_without_an_update", func(t *testing.T) {
		run := fixture(t, "C001")
		first, err := run.writeConfiguredSegments(ctx, 8)
		if err != nil || len(first) != 2 || countSegments(t, run) != 2 {
			t.Fatalf("write = %v, err = %v", first, err)
		}
		exec(t, `UPDATE answer_segment SET status='accepted' WHERE id=$1`, first["Q17"])
		read := func() string {
			var page, status, xid string
			if err := db.QueryRowContext(ctx, `SELECT submission_page_id::text,status,xmin::text FROM answer_segment WHERE id=$1`, first["Q17"]).Scan(&page, &status, &xid); err != nil {
				t.Fatal(err)
			}
			if page != run.pages[1].ID || status != "accepted" {
				t.Fatalf("Q17 belongs to %s, status %s", page, status)
			}
			return xid
		}
		// xmin 可发现值未变的 UPDATE。这类更新也会触发正式库的处理投影，重放应只保留已有行。
		xid := read()
		replay, err := run.writeConfiguredSegments(ctx, 8)
		if err != nil || !reflect.DeepEqual(first, replay) || read() != xid {
			t.Fatalf("replay changed stored segments: first=%v replay=%v err=%v", first, replay, err)
		}
	})
	t.Run("rejects_revision_and_page_mismatch", func(t *testing.T) {
		run := fixture(t, "C002")
		if _, err := run.writeConfiguredSegments(ctx, 7); err == nil || !strings.Contains(err.Error(), "revision changed") {
			t.Fatalf("stale revision error = %v", err)
		}
		run.pages[1].ID = run.pages[0].ID
		if _, err := run.writeConfiguredSegments(ctx, 8); err == nil || !strings.Contains(err.Error(), "does not match the imported file") {
			t.Fatalf("page mismatch error = %v", err)
		}
		if count := countSegments(t, run); count != 0 {
			t.Fatalf("rejected submission left %d segments", count)
		}
	})
	t.Run("rolls_back_when_last_segment_points_to_the_wrong_page", func(t *testing.T) {
		run := fixture(t, "C003")
		exec(t, `INSERT INTO answer_segment(tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status)
VALUES($1,$2,$3,$4,'Q17','[0.2,0.3,0.3,0.4]','configured_answer_area','generated')`, tenant, run.submissionID, run.pages[0].ID, q17)
		if output, err := run.writeConfiguredSegments(ctx, 8); output != nil || err == nil || !strings.Contains(err.Error(), "existing segment does not match Q17") {
			t.Fatalf("last question result = %v, err = %v", output, err)
		}
		var questionNo string
		if err := db.QueryRowContext(ctx, `SELECT question_no FROM answer_segment WHERE tenant_id=$1 AND submission_id=$2`, tenant, run.submissionID).Scan(&questionNo); err != nil || countSegments(t, run) != 1 || questionNo != "Q17" {
			t.Fatalf("expected only the original segment after rollback: got %q, err=%v", questionNo, err)
		}
	})
}

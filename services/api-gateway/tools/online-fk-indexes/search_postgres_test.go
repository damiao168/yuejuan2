package main

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestPostgresOnlineSearchIndexes(t *testing.T) {
	config := postgresIndexFixtureConfig(t)
	config.RuntimeParams["search_path"] = "pg_catalog"
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	schema := "search_online_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quotedSchema := pgx.Identifier{schema}.Sanitize()
	exec := func(statement string) {
		t.Helper()
		if _, err := conn.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + quotedSchema)
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := conn.Exec(cleanup, "DROP SCHEMA "+quotedSchema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	created := map[string]bool{}
	for _, spec := range searchIndexes {
		if created[spec.table] {
			continue
		}
		exec("CREATE TABLE " + pgx.Identifier{schema, spec.table}.Sanitize() +
			" (LIKE " + pgx.Identifier{"public", spec.table}.Sanitize() + ")")
		created[spec.table] = true
	}
	items := pgx.Identifier{schema, "question_bank_item_version"}.Sanitize()
	studentIndex := pgx.Identifier{schema, searchIndexes[0].name}.Sanitize()
	victim := searchIndexes[4]
	wrongIndex := pgx.Identifier{victim.name}.Sanitize()
	conflict := func() {
		t.Helper()
		if err := runBatch(ctx, conn, schema, searchIndexes, true, io.Discard); err == nil || !strings.Contains(err.Error(), "name_conflict") {
			t.Fatalf("incorrect same-name index must stop the batch: %v", err)
		}
	}
	extension := func() trigramOperator {
		t.Helper()
		op, err := resolveTrigram(ctx, conn, searchIndexes)
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	initial := extension()
	if err := runBatch(ctx, conn, schema, searchIndexes, false, io.Discard); err == nil {
		t.Fatal("check accepted missing indexes")
	}
	exec("CREATE INDEX " + wrongIndex + " ON " + items + " (id)")
	conflict()
	if got := extension().oid; got != initial.oid {
		t.Fatalf("read-only check or failed preflight changed extension: %d -> %d", initial.oid, got)
	}
	var absent bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NULL", studentIndex).Scan(&absent); err != nil || !absent {
		t.Fatalf("batch created other indexes despite the conflict: %v", err)
	}
	exec("DROP INDEX " + pgx.Identifier{schema, victim.name}.Sanitize())
	for _, apply := range []bool{true, false, true} {
		if err := runBatch(ctx, conn, schema, searchIndexes, apply, io.Discard); err != nil {
			t.Fatalf("index batch (apply=%t): %v", apply, err)
		}
	}
	searchIndexOID := func() (oid uint32) {
		t.Helper()
		if err := conn.QueryRow(ctx, "SELECT to_regclass($1)::oid", studentIndex).Scan(&oid); err != nil {
			t.Fatal(err)
		}
		return oid
	}
	before := searchIndexOID()
	// 即使索引类型和操作符类匹配，只要题干表达式有变化，就不能视为已部署。
	exec("DROP INDEX " + pgx.Identifier{schema, victim.name}.Sanitize())
	exec("CREATE INDEX " + wrongIndex + " ON " + items + " USING gin ((content->>'question_type') " +
		pgx.Identifier{extension().schema, "gin_trgm_ops"}.Sanitize() + ")")
	conflict()
	if got := searchIndexOID(); got != before {
		t.Fatalf("retry changed an unrelated valid index: %d -> %d", before, got)
	}
	exec("DROP INDEX " + pgx.Identifier{schema, victim.name}.Sanitize())
	if err := runBatch(ctx, conn, schema, searchIndexes, true, io.Discard); err != nil {
		t.Fatal(err)
	}
	t.Run("worker_attempt_retention", func(t *testing.T) {
		// 留存模式只安装一个部分索引。先校验缺失，再连续安装和读取，覆盖目录对部分条件的规范化。
		if _, err := conn.Exec(ctx, "CREATE TABLE "+pgx.Identifier{schema, "agent_worker_task_attempt"}.Sanitize()+
			" (LIKE public.agent_worker_task_attempt)"); err != nil {
			t.Fatal(err)
		}
		if err := runBatch(ctx, conn, schema, retentionIndexes, false, io.Discard); err == nil || !strings.Contains(err.Error(), "missing") {
			t.Fatalf("check should report the missing retention index: %v", err)
		}
		for _, apply := range []bool{true, false, true} {
			if err := runBatch(ctx, conn, schema, retentionIndexes, apply, io.Discard); err != nil {
				t.Fatalf("retention index batch (apply=%t): %v", apply, err)
			}
		}
	})
	exec("SET enable_seqscan=off")
	lines, err := conn.Query(ctx, "EXPLAIN SELECT id FROM "+items+" WHERE content->>'stem' ILIKE '%keyword%' ESCAPE E'\\\\'")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := pgx.CollectRows(lines, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(plan, "\n"), victim.name) {
		t.Fatalf("stem predicate cannot use the expected index:\n%v", plan)
	}

	tenant, batch, after := uuid.New(), uuid.New(), uuid.New()
	stamp := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		index string
		sql   string
		args  []any
	}{
		{
			index: "idx_seed_observation_tenant_cursor",
			sql: "EXPLAIN SELECT id FROM " + pgx.Identifier{schema, "seed_observation"}.Sanitize() +
				" WHERE tenant_id=$1 AND (observed_at,id)<($2,$3) ORDER BY observed_at DESC,id DESC LIMIT 101",
			args: []any{tenant, stamp, after},
		},
		{
			index: "idx_capture_page_live_batch_cursor",
			sql: "EXPLAIN SELECT id FROM " + pgx.Identifier{schema, "capture_page"}.Sanitize() +
				" WHERE tenant_id=$1 AND capture_batch_id=$2 AND deleted_at IS NULL AND (created_at,id)>($3,$4) ORDER BY created_at,id LIMIT 101",
			args: []any{tenant, batch, stamp, after},
		},
		{
			index: "idx_page_registration_submission_cursor",
			sql: "EXPLAIN SELECT id FROM " + pgx.Identifier{schema, "page_registration_run"}.Sanitize() +
				" WHERE tenant_id=$1 AND submission_page_id=$2 AND deleted_at IS NULL AND (created_at,id)<($3,$4) ORDER BY created_at DESC,id DESC LIMIT 101",
			args: []any{tenant, batch, stamp, after},
		},
		{
			index: "idx_capture_file_live_batch_cursor",
			sql: "EXPLAIN SELECT id FROM " + pgx.Identifier{schema, "capture_file"}.Sanitize() +
				" WHERE tenant_id=$1 AND capture_batch_id=$2 AND deleted_at IS NULL AND (created_at,id)>($3,$4) ORDER BY created_at,id LIMIT 101",
			args: []any{tenant, batch, stamp, after},
		},
		{
			index: "idx_capture_page_live_batch_submission",
			sql: "EXPLAIN SELECT submission_id::text,count(*)::int FROM " + pgx.Identifier{schema, "capture_page"}.Sanitize() +
				" WHERE tenant_id=$1 AND capture_batch_id=$2 AND deleted_at IS NULL AND status<>'deleted' AND submission_id IS NOT NULL" +
				" AND submission_id>$3 GROUP BY submission_id ORDER BY capture_page.submission_id LIMIT 21",
			args: []any{tenant, batch, after},
		},
		{
			index: "idx_capture_file_batch_pending",
			sql: "EXPLAIN SELECT EXISTS(SELECT 1 FROM " + pgx.Identifier{schema, "capture_file"}.Sanitize() +
				" WHERE tenant_id=$1 AND capture_batch_id=$2 AND deleted_at IS NULL AND status IN ('uploaded','queued','processing'))",
			args: []any{tenant, batch},
		},
		{
			index: "idx_capture_page_live_batch_sequence_cursor",
			sql: "EXPLAIN SELECT id FROM " + pgx.Identifier{schema, "capture_page"}.Sanitize() +
				" WHERE tenant_id=$1 AND capture_batch_id=$2 AND deleted_at IS NULL AND (sequence_no,id)>($3,$4) ORDER BY sequence_no,id LIMIT 21",
			args: []any{tenant, batch, 50, after},
		},
		{
			index: "idx_capture_file_live_batch_failed_cursor",
			sql: "EXPLAIN SELECT id FROM " + pgx.Identifier{schema, "capture_file"}.Sanitize() +
				" WHERE tenant_id=$1 AND capture_batch_id=$2 AND deleted_at IS NULL AND status='failed' AND (created_at,id)>($3,$4) ORDER BY created_at,id LIMIT 21",
			args: []any{tenant, batch, stamp, after},
		},
		{
			index: "idx_ai_grade_live_segment_cursor",
			sql: "EXPLAIN SELECT id FROM " + pgx.Identifier{schema, "ai_grade"}.Sanitize() +
				" WHERE tenant_id=$1 AND answer_segment_id=$2 AND deleted_at IS NULL AND (created_at,id)<($3,$4) ORDER BY created_at DESC,id DESC LIMIT 101",
			args: []any{tenant, batch, stamp, after},
		},
		{
			index: "idx_answer_group_question_summary_cursor",
			sql: "EXPLAIN SELECT id FROM " + pgx.Identifier{schema, "answer_group"}.Sanitize() +
				" WHERE tenant_id=$1 AND exam_id=$2 AND question_id=$3 AND (-member_count,id)>($4,$5) ORDER BY -member_count,id LIMIT 26",
			args: []any{tenant, batch, uuid.New(), -100, after},
		},
		{
			index: "idx_answer_group_member_outlier",
			sql: "EXPLAIN SELECT segment_id FROM " + pgx.Identifier{schema, "answer_group_member"}.Sanitize() +
				" WHERE tenant_id=$1 AND group_id=$2 AND is_outlier",
			args: []any{tenant, batch},
		},
	} {
		rows, err := conn.Query(ctx, tc.sql, tc.args...)
		if err != nil {
			t.Fatal(err)
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		actual := strings.Join(lines, "\n")
		if !strings.Contains(actual, tc.index) || strings.Contains(actual, "Sort") {
			t.Fatalf("cursor path must read directly from %s:\n%s", tc.index, actual)
		}
		t.Logf("%s supports ordered cursor seek", tc.index)
	}
}

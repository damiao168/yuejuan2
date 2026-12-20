package backmark

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresBackmarkCountsAndFilteredCursorPages(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// 单个连接和临时表将此测试与所有持久化租户数据隔离，即使在开发数据库执行也如此。
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TEMP TABLE backmark_item (
id uuid, tenant_id uuid, batch_id uuid, review_task_id uuid, original_grade_id uuid,
reassigned_task_id uuid, new_grade_id uuid, original_reviewer_id uuid, reassigned_to uuid,
original_score float8, max_score float8, new_score float8, diff float8, status text,
revision bigint, created_at timestamptz, updated_at timestamptz)`)
	if err != nil {
		t.Fatal(err)
	}
	const tenantID = "00000000-0000-0000-0000-000000000001"
	const batchID = "00000000-0000-0000-0000-000000000002"
	_, err = db.Exec(`INSERT INTO backmark_item
SELECT ('00000000-0000-0000-0000-' || lpad(i::text,12,'0'))::uuid,
$1::uuid, $2::uuid, $2::uuid, $2::uuid, NULL::uuid, NULL::uuid, $2::uuid, $2::uuid,
3,5,CASE WHEN i>50 THEN 1 ELSE 3 END,CASE WHEN i>50 THEN -2 ELSE 0 END,
CASE WHEN i>50 THEN 'regrade_required' ELSE 'diff_ready' END,1,
'2026-09-15T01:00:00Z'::timestamptz,'2026-09-15T01:00:00Z'::timestamptz
FROM generate_series(1,55) i`, tenantID, batchID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO backmark_item (id,tenant_id,batch_id,status)
VALUES ('00000000-0000-0000-0000-000000000099','00000000-0000-0000-0000-000000000003',$1::uuid,'regrade_required')`, batchID)
	if err != nil {
		t.Fatal(err)
	}
	store := NewPostgresStore(db)
	counts, err := store.GetStatusCounts(context.Background(), tenantID, batchID)
	if err != nil || counts.RegradeRequiredCount != 5 || counts.CompletedCount != 55 || counts.PendingCount != 0 {
		t.Fatalf("counts=%#v err=%v", counts, err)
	}
	first, err := store.ListBatchItems(context.Background(), tenantID, batchID, PageOptions{Limit: 50})
	if err != nil || len(first) != 50 {
		t.Fatalf("first items=%d err=%v", len(first), err)
	}
	for _, item := range first {
		if item.Status == ItemRegradeRequired {
			t.Fatal("severe item appeared on first page")
		}
	}
	filtered, err := store.ListBatchItems(context.Background(), tenantID, batchID, PageOptions{Limit: 2, Status: ItemRegradeRequired})
	if err != nil || len(filtered) != 2 {
		t.Fatalf("filtered items=%d err=%v", len(filtered), err)
	}
	last := filtered[1]
	second, err := store.ListBatchItems(context.Background(), tenantID, batchID, PageOptions{Limit: 10, Status: ItemRegradeRequired, CursorID: last.ID, CursorCreatedAt: last.CreatedAt})
	if err != nil || len(second) != 3 || second[0].ID == filtered[0].ID {
		t.Fatalf("second items=%#v err=%v", second, err)
	}
	if _, err := db.Exec(`CREATE TEMP TABLE exam(id uuid,tenant_id uuid,name text,subject text);
        CREATE TEMP TABLE review_task(id uuid,tenant_id uuid,exam_id uuid,question_no text,anonymous_code text);
        INSERT INTO exam SELECT DISTINCT batch_id,tenant_id,'exam','math' FROM backmark_item;
        INSERT INTO review_task SELECT DISTINCT review_task_id,tenant_id,batch_id,'Q1','A1' FROM backmark_item WHERE review_task_id IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	id := first[0].ID
	if _, err := db.Exec(`UPDATE backmark_item SET status='pending' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		grader string
		ids    []string
		count  int
	}{
		{batchID, []string{id, id, "bad", first[1].ID}, 1},
		{batchID, []string{strings.ReplaceAll(id, "-", "")}, 0},
		{tenantID, []string{id}, 0},
	} {
		got, err := store.AssignedQueueSummaries(t.Context(), tenantID, tc.grader, tc.ids)
		if err != nil || len(got) != tc.count || (tc.count == 1 && got[id].AnonymousCode != "A1") {
			t.Fatalf("assigned queue summaries: %+v err=%v", got, err)
		}
	}
}

func TestPostgresBackmarkBatchUUIDFiltersPreserveLookupAndScope(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is not set")
	}
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	ctx := t.Context()
	_, err = database.ExecContext(ctx, `CREATE TEMP TABLE exam (id uuid, tenant_id uuid, school_id uuid, deleted_at timestamptz);
CREATE TEMP TABLE exam_class (tenant_id uuid, exam_id uuid, class_id uuid, deleted_at timestamptz);
CREATE TEMP TABLE backmark_batch (
  id uuid, tenant_id uuid, exam_id uuid, question_id uuid, source_incident_id text,
  selector_json jsonb, policy_json jsonb, affected_count integer, status text,
  created_by uuid, created_at timestamptz, updated_at timestamptz
)`)
	if err != nil {
		t.Fatal(err)
	}
	const tenant = "a0000000-0000-0000-0000-000000000001"
	const otherTenant = "a0000000-0000-0000-0000-000000000002"
	const exam = "b0000000-0000-0000-0000-000000000003"
	const otherExam = "b0000000-0000-0000-0000-000000000004"
	const question = "c0000000-0000-0000-0000-000000000004"
	for _, testRow := range []struct{ id, tenant, exam string }{{exam, tenant, exam}, {otherExam, tenant, otherExam}, {question, otherTenant, exam}} {
		_, err = database.ExecContext(ctx, `INSERT INTO backmark_batch VALUES ($1,$2,$3,$4,'','{}','{}',0,'pending',$1,now(),now())`, testRow.id, testRow.tenant, testRow.exam, question)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err = database.ExecContext(ctx, `INSERT INTO exam (id,tenant_id) VALUES ($1,$2),($3,$2)`, exam, tenant, otherExam); err != nil {
		t.Fatal(err)
	}
	store := NewPostgresStore(database)
	page := PageOptions{Limit: 10, Access: auth.ExamCollectionAccess{
		Scope: &auth.AccessScope{TenantID: tenant, ActorID: tenant, ExamIDs: []string{exam}},
	}}
	for _, filter := range []struct {
		exam, question string
		want           int
	}{
		{exam, question, 1}, {"", "", 1}, {otherExam, question, 0},
		{strings.ToUpper(exam), question, 0}, {exam, "malformed", 0},
	} {
		rows, err := store.ListBatches(ctx, tenant, filter.exam, filter.question, page)
		if err != nil || len(rows) != filter.want || len(rows) == 1 && rows[0].ID != exam {
			t.Fatalf("filter (%q,%q) returned %#v and %v, want %d matching authorized batches", filter.exam, filter.question, rows, err, filter.want)
		}
	}
}

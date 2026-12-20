package backmark

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"
)

type schoolDateStore struct {
	*MemoryStore
	timezone string
}

func (s *schoolDateStore) TenantTimezone(context.Context, string) (string, error) {
	return s.timezone, nil
}

func TestSchoolDatePreviewAndCreateFreezeTenantTimezone(t *testing.T) {
	ctx := t.Context()
	store := &schoolDateStore{MemoryStore: NewMemoryStore(), timezone: "Asia/Shanghai"}
	service := NewService(store)
	store.SeedSource(SourceTask{ReviewTaskID: "task", OriginalGradeID: "grade", OriginalReviewer: "original", OriginalScore: 1, MaxScore: 2,
		GradedAt: time.Date(2026, 3, 8, 12, 0, 0, 0, time.UTC)})
	dates := SchoolDateRange{From: "2026-03-08", To: "2026-03-08"}
	selector := Selector{SchoolDateRange: &dates}
	preview, err := service.Preview(ctx, "tenant", "exam", "question", selector)
	if err != nil || preview.AffectedCount != 1 || preview.SchoolTimezone != "Asia/Shanghai" || preview.SelectorHash == "" {
		t.Fatalf("preview=%#v err=%v", preview, err)
	}
	input := CreateInput{SourceIncidentID: "incident", ReassignedTo: "recipient", Selector: selector, SelectorHash: preview.SelectorHash}
	// 老时区和新时区匹配同一份任务时，也要重新确认日期范围所用的时区。
	store.timezone = "America/Los_Angeles"
	if _, err := service.Create(ctx, "tenant", "exam", "question", "admin", input); !errors.Is(err, ErrPreviewStale) {
		t.Fatalf("create with stale timezone: %v", err)
	}
	preview, err = service.Preview(ctx, "tenant", "exam", "question", selector)
	if err != nil || preview.AffectedCount != 1 || preview.SchoolTimezone != store.timezone {
		t.Fatalf("updated preview=%#v err=%v", preview, err)
	}
	input.SelectorHash = preview.SelectorHash
	result, err := service.Create(ctx, "tenant", "exam", "question", "admin", input)
	if err != nil || len(result.Items) != 1 || result.Batch.Selector.SchoolDateRange == nil || result.Batch.Selector.SchoolDateRange.Timezone != store.timezone {
		t.Fatalf("result=%#v err=%v", result, err)
	}
	if dates.Timezone != "" {
		t.Fatalf("service mutated request: %#v", dates)
	}
}

func TestSchoolDateSelectorRejectsInvalidOrAmbiguousInput(t *testing.T) {
	service := NewService(NewMemoryStore())
	for _, selector := range []Selector{
		{SchoolDateRange: &SchoolDateRange{From: "2026-02-29", To: "2026-03-01"}},
		{SchoolDateRange: &SchoolDateRange{From: "2026-03-02", To: "2026-03-01"}},
		{SchoolDateRange: &SchoolDateRange{From: "2026-03-01", To: "2026-03-01", Timezone: "Asia/Shanghai"}},
		{SchoolDateRange: &SchoolDateRange{From: "2026-03-01", To: "2026-03-01"}, TimeRange: &TimeRange{}},
		{SchoolDateRange: &SchoolDateRange{From: "2026-03-01"}},
	} {
		if _, err := service.Preview(t.Context(), "tenant", "exam", "question", selector); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("selector=%#v err=%v", selector, err)
		}
	}
}

func TestPostgresBackmarkSchoolDatesUseActiveTenantAndBothDSTOffsets(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	// 临时表共用一个连接，查询走正式 Store，测试不写入持久化的租户与评分记录。
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `
CREATE TEMP TABLE tenant (id uuid, timezone text, status text, deleted_at timestamptz);
CREATE TEMP TABLE review_task (id uuid, tenant_id uuid, exam_id uuid, question_id uuid, status text, deleted_at timestamptz);
CREATE TEMP TABLE human_grade (id uuid, tenant_id uuid, review_task_id uuid, reviewer_id uuid, score float8, max_score float8, created_at timestamptz, deleted_at timestamptz)`); err != nil {
		t.Fatal(err)
	}
	const (
		la       = "00000000-0000-0000-0000-000000000001"
		shanghai = "00000000-0000-0000-0000-000000000002"
		exam     = "00000000-0000-0000-0000-000000000010"
		question = "00000000-0000-0000-0000-000000000011"
	)
	if _, err := db.ExecContext(ctx, `INSERT INTO tenant (id, timezone, status) VALUES ($1,'America/Los_Angeles','active'),($2,'Asia/Shanghai','active')`, la, shanghai); err != nil {
		t.Fatal(err)
	}
	// 回拨日期有两个 01:30。它还包含最后一微秒，但不包含第二天的午夜和当日之后的新版评分。
	for i, gradedAt := range []string{
		"2026-11-01T06:59:59.999999Z", "2026-11-01T07:00:00Z", "2026-11-01T08:30:00Z", "2026-11-01T09:30:00Z",
		"2026-11-02T07:59:59.999999Z", "2026-11-02T08:00:00Z", "2026-11-01T10:00:00Z",
		"2026-03-08T07:59:59.999999Z", "2026-03-08T08:00:00Z", "2026-03-09T06:59:59.999999Z", "2026-03-09T07:00:00Z",
	} {
		if _, err := db.ExecContext(ctx, `
WITH inserted AS (
  INSERT INTO review_task (id, tenant_id, exam_id, question_id, status)
  SELECT gen_random_uuid(), id, $2, $3, 'completed' FROM tenant
  RETURNING id, tenant_id
)
INSERT INTO human_grade (id, tenant_id, review_task_id, reviewer_id, score, max_score, created_at)
SELECT gen_random_uuid(), tenant_id, id, $2, $4, 10, $1::timestamptz FROM inserted`, gradedAt, exam, question, float64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO human_grade (id, tenant_id, review_task_id, reviewer_id, score, max_score, created_at)
SELECT gen_random_uuid(), tenant_id, review_task_id, reviewer_id, score, max_score, '2026-11-02T08:05:00Z'
FROM human_grade WHERE score = 6`); err != nil {
		t.Fatal(err)
	}
	store := NewPostgresStore(db)
	service := NewService(store)
	selector := Selector{SchoolDateRange: &SchoolDateRange{From: "2026-11-01", To: "2026-11-01"}}
	for _, tc := range []struct {
		tenant, zone, from, to string
	}{
		{la, "America/Los_Angeles", "2026-11-01T07:00:00Z", "2026-11-02T07:59:59.999999Z"},
		{shanghai, "Asia/Shanghai", "2026-11-01T06:59:59.999999Z", "2026-11-01T09:30:00Z"},
	} {
		preview, err := service.Preview(ctx, tc.tenant, exam, question, selector)
		if err != nil || preview.AffectedCount != 4 || preview.SchoolTimezone != tc.zone || preview.TimeRange.From == nil || preview.TimeRange.To == nil ||
			preview.TimeRange.From.Format(time.RFC3339Nano) != tc.from || preview.TimeRange.To.Format(time.RFC3339Nano) != tc.to {
			t.Fatalf("tenant %s preview=%#v err=%v", tc.zone, preview, err)
		}
	}
	// 跳时日期只有 23 小时。使用固定的 24 小时跨度会纳入第二天的第一笔评分。
	spring, err := service.Preview(ctx, la, exam, question, Selector{SchoolDateRange: &SchoolDateRange{From: "2026-03-08", To: "2026-03-08"}})
	if err != nil || spring.AffectedCount != 2 || spring.TimeRange.From == nil || spring.TimeRange.To == nil ||
		spring.TimeRange.From.Format(time.RFC3339Nano) != "2026-03-08T08:00:00Z" || spring.TimeRange.To.Format(time.RFC3339Nano) != "2026-03-09T06:59:59.999999Z" {
		t.Fatalf("spring preview=%#v err=%v", spring, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE tenant SET status='disabled' WHERE id=$1`, la); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Preview(ctx, la, exam, question, selector); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("disabled tenant timezone lookup: %v", err)
	}
}

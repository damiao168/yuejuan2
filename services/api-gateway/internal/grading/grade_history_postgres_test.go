package grading

import (
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPostgresGradeHistoryPagesRetainOldVersions(t *testing.T) {
	ctx, db := newOMRRetryFixture(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	tenant, otherTenant := uuid.NewString(), uuid.NewString()
	segment, otherSegment, submission, page, question, actor := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, row := range [][2]string{{segment, question}, {otherSegment, uuid.NewString()}} {
		exec(`
INSERT INTO answer_segment(id,tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status)
VALUES($1,$2,$3,$4,$5,'1','{"x":0.1,"y":0.1,"width":0.2,"height":0.2}','configured_answer_area','accepted')
`, row[0], tenant, submission, page, row[1])
	}
	stamp := time.Date(2026, 11, 26, 8, 30, 0, 123000, time.UTC)
	const oldest = "00000000-0000-4000-8000-000000000001"
	exec(`
INSERT INTO ai_grade(id,tenant_id,answer_segment_id,question_id,question_no,question_type,answer_version,grader_type,rule_version,
  suggested_score,max_score,confidence,needs_human_review,created_by,created_at)
VALUES($1,$2,$3,$4,'1','single_choice','older-frozen-input','rule_based_objective','v1',1,1,0.9,false,$5,$6)
`, oldest, tenant, segment, question, actor, stamp)
	exec(`
INSERT INTO ai_grade(tenant_id,answer_segment_id,question_id,question_no,question_type,answer_version,grader_type,rule_version,
  suggested_score,max_score,confidence,needs_human_review,created_by,created_at,deleted_at)
SELECT $1,$2,$3,'1','single_choice',n::text,'rule_based_objective','v1',1,1,0.9,false,$4,$5,
       CASE WHEN n=101 THEN $5::timestamptz END
FROM generate_series(1,101) n
`, tenant, segment, question, actor, stamp)
	for _, wrong := range [][2]string{{otherTenant, segment}, {tenant, otherSegment}} {
		exec(`
INSERT INTO ai_grade(tenant_id,answer_segment_id,question_id,question_no,question_type,answer_version,grader_type,rule_version,
  suggested_score,max_score,confidence,needs_human_review,created_by,created_at)
VALUES($1,$2,$3,'1','single_choice','hidden','rule_based_objective','v1',1,1,0.9,false,$4,$5)
`, wrong[0], wrong[1], question, actor, stamp.Add(time.Second))
	}
	handler := NewHandler(NewPostgresStore(db), NewEngine(), nil)
	first := readGradeHistory(t, handler, tenant, segment, "?limit=100")
	if len(first.Grades) != 100 || !first.HasMore || first.NextCursor == "" {
		t.Fatalf("unexpected grade history head: count=%d more=%v", len(first.Grades), first.HasMore)
	}
	tail := readGradeHistory(t, handler, tenant, segment, "?cursor="+url.QueryEscape(first.NextCursor))
	if len(tail.Grades) != 1 || tail.Grades[0].ID != oldest || tail.Grades[0].AnswerVersion != "older-frozen-input" || tail.HasMore {
		t.Fatalf("older grade missing after bounded history seek: %+v", tail)
	}
	legacy := readGradeHistory(t, handler, tenant, segment, "")
	if len(legacy.Grades) != 101 || legacy.Grades[100].ID != oldest {
		t.Fatalf("legacy history lost an older grade: count=%d", len(legacy.Grades))
	}
}

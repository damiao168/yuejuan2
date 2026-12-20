package answergroup

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/goldpaper"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

type teacherReferenceQueryTrace struct {
	query string
	args  []any
}

func (trace *teacherReferenceQueryTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "FROM grading_gold_paper gp") {
		trace.query, trace.args = data.SQL, data.Args
	}
	return ctx
}

func (*teacherReferenceQueryTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPostgresGroupSummaryReadsOnlyCurrentTeacherReferenceVersions(t *testing.T) {
	f := newGroupSourceFixture(t)
	for _, table := range []string{"grading_gold_paper", "grading_gold_paper_version"} {
		f.exec(t, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)")
	}
	addPaper := func(tenant, exam, question, id, submission, status, pool string, activeVersion, versionCount int) {
		t.Helper()
		f.exec(t, `INSERT INTO grading_gold_paper
 (id,tenant_id,exam_id,question_id,submission_id,status,quality_pool,nominated_by,active_version,retired_by,retired_at,created_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,NULLIF($9,0),CASE WHEN $6='retired' THEN $8::uuid END,
       CASE WHEN $6='retired' THEN now() END,'2026-01-01 00:00:00+00')`,
			id, tenant, exam, question, submission, status, pool, f.actor, activeVersion)
		f.exec(t, `INSERT INTO grading_gold_paper_version
 (tenant_id,gold_paper_id,version,exam_question_snapshot_id,reference_score,max_score,rubric_snapshot_json,explanation,
  trait_scores_json,error_tags_json,source_grade_ids_json,nominated_by,approved_by,approved_at,
  frozen_answer_segment_id,frozen_crop_file_asset_id,frozen_crop_sha256,frozen_crop_owner_type,frozen_crop_owner_id)
SELECT $1,$2,n,$3,1.5,2,'{}','version ' || n,
       CASE WHEN $5>1 AND n=$5 THEN '{"reasoning":1}' ELSE '{}' END::jsonb,
       CASE WHEN $5>1 AND n=$5 THEN '["omission"]' ELSE '[]' END::jsonb,
       '["source-grade"]',$4,CASE WHEN n<=$5 THEN $4::uuid END,CASE WHEN n<=$5 THEN now() END,
       gen_random_uuid(),gen_random_uuid(),repeat('a',64),'answer_segment_crop',gen_random_uuid()
FROM generate_series(1,$6::int) n`, tenant, id, f.snapshot, f.actor, activeVersion, versionCount)
	}
	const firstID = "00000000-0000-0000-0000-000000000001"
	const secondID = "00000000-0000-0000-0000-000000000002"
	const history = 4096
	firstSubmission, secondSubmission := uuid.NewString(), uuid.NewString()
	// 同一金标有大量审批历史和较新的待审版本。教师参考只能展示生效指针，且同一创建时间按 ID 排序。
	addPaper(f.tenant, f.exam, f.question, secondID, secondSubmission, "active", goldpaper.PoolCalibration, 1, 1)
	addPaper(f.tenant, f.exam, f.question, firstID, firstSubmission, "active", goldpaper.PoolBlind, history+1, history+2)
	addPaper(f.tenant, f.exam, f.question, uuid.NewString(), uuid.NewString(), "retired", goldpaper.PoolCalibration, 1, 1)
	addPaper(f.tenant, f.exam, f.question, uuid.NewString(), uuid.NewString(), "pending_approval", goldpaper.PoolCalibration, 0, 1)
	addPaper(uuid.NewString(), f.exam, f.question, uuid.NewString(), uuid.NewString(), "active", goldpaper.PoolCalibration, 1, 1)
	addPaper(f.tenant, uuid.NewString(), f.question, uuid.NewString(), uuid.NewString(), "active", goldpaper.PoolCalibration, 1, 1)
	addPaper(f.tenant, f.exam, uuid.NewString(), uuid.NewString(), uuid.NewString(), "active", goldpaper.PoolCalibration, 1, 1)
	f.exec(t, `ANALYZE grading_gold_paper,grading_gold_paper_version`)

	trace := &teacherReferenceQueryTrace{}
	config := f.cfg.Copy()
	config.Tracer = trace
	tracedDB := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = tracedDB.Close() })
	path := fmt.Sprintf("/api/v1/exams/%s/questions/%s/answer-groups/summary?limit=1", f.exam, f.question)
	read := func(reader goldpaper.ActiveApprovedReader) []TeacherReferenceCase {
		t.Helper()
		guard := func(next http.HandlerFunc) http.Handler { return next }
		mux := http.NewServeMux()
		RegisterRoutes(mux, NewHandlerWithReferences(f.store, nil, reader), guard, guard)
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = req.WithContext(auth.WithUser(f.ctx, auth.User{ID: f.actor, TenantID: f.tenant}))
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		var body struct {
			References []TeacherReferenceCase `json:"teacher_reference_cases"`
		}
		if res.Code != http.StatusOK {
			t.Fatalf("summary returned %d: %s", res.Code, res.Body.String())
		}
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.References
	}
	want := []TeacherReferenceCase{
		{GoldPaperID: firstID, SubmissionID: firstSubmission, Version: history + 1, ReferenceScore: 1.5, MaxScore: 2,
			Explanation: fmt.Sprintf("version %d", history+1), TraitScores: map[string]any{"reasoning": float64(1)}, ErrorTags: []string{"omission"}},
		{GoldPaperID: secondID, SubmissionID: secondSubmission, Version: 1, ReferenceScore: 1.5, MaxScore: 2,
			Explanation: "version 1", TraitScores: map[string]any{}},
	}
	if got := read(goldpaper.NewPostgresStore(tracedDB)); !reflect.DeepEqual(got, want) {
		t.Fatalf("current teacher references = %+v, want %+v", got, want)
	}
	if trace.query == "" {
		t.Fatal("did not capture the production reference query")
	}
	var rawPlan []byte
	if err := f.db.QueryRowContext(f.ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+trace.query, trace.args...).Scan(&rawPlan); err != nil {
		t.Fatal(err)
	}
	var plans []struct{ Plan groupConfirmationSourcePlan }
	if err := json.Unmarshal(rawPlan, &plans); err != nil || len(plans) != 1 {
		t.Fatalf("read version query plan: %v %s", err, rawPlan)
	}
	rows := plans[0].Plan.scannedRows("grading_gold_paper_version")
	if rows != float64(len(want)) || !strings.Contains(string(rawPlan), "version = gp.active_version") {
		t.Fatalf("expected two version point lookups, visited %.0f rows: %s", rows, rawPlan)
	}
	t.Logf("reference summary visited %.0f version rows across %d same-paper historical versions", rows, history)

	// 只实现旧接口的读者仍可为页面提供参考，完整版本读取也保持原有用途。
	fullStore := goldpaper.NewPostgresStore(f.db)
	if got := read(struct{ goldpaper.ActiveApprovedReader }{fullStore}); !reflect.DeepEqual(got, want) {
		t.Fatalf("reference fallback = %+v, want %+v", got, want)
	}
	full, err := fullStore.ListActiveApproved(f.ctx, f.tenant, f.exam, f.question)
	if err != nil || len(full) != 2 || len(full[0].Versions) != history+2 || full[0].Versions[history+1].ApprovedAt != nil {
		t.Fatalf("complete reader no longer preserves version history: %v", err)
	}
}

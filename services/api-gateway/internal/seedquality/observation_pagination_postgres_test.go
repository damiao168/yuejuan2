package seedquality

import (
	"context"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/pagination"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// 隔离 schema 保留正式列类型，验证真实 SQL 在分页截断前执行校级权限与租户过滤。
func TestPostgresObservationPagination(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_REVIEW_PG_DSN")
	if dsn == "" {
		t.Skip("EDUGRADE_REVIEW_PG_DSN is required for seed observation pagination integration")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	admin := stdlib.OpenDB(*config)
	defer admin.Close()
	schema := "seed_observation_pages_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	config.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*config)
	defer db.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"exam", "exam_class", "seed_task", "seed_observation"} {
		exec("CREATE TABLE " + table + " AS TABLE public." + table + " WITH NO DATA")
	}

	tenantA, tenantB, schoolA, schoolB := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	examA, examB, question, grader, gold := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO exam(id,tenant_id,school_id) VALUES($1,$3,$4),($2,$3,$5)`, examA, examB, tenantA, schoolA, schoolB)
	observedAt := time.Date(2026, 11, 20, 10, 30, 0, 123000, time.UTC)
	put := func(number int, tenantID, examID string, at time.Time) {
		id := observationFixtureID(number)
		exec(`INSERT INTO seed_task(id,tenant_id,max_score) VALUES($1,$2,5)`, id, tenantID)
		exec(`INSERT INTO seed_observation(id,tenant_id,seed_task_id,exam_id,question_id,grader_id,gold_paper_id,gold_version,
submitted_score,reference_score,rubric_selection_json,error,observation_kind,trait_observation_json,observed_at)
VALUES($1,$2,$1,$3,$4,$5,$6,1,4,3,'{}',1,'trait','{}',$7)`, id, tenantID, examID, question, grader, gold, at)
	}
	put(5, tenantB, examA, observedAt)
	put(4, tenantA, examA, observedAt)
	put(3, tenantA, examB, observedAt)
	put(2, tenantA, examA, observedAt)
	put(1, tenantA, examA, observedAt.Add(-time.Second))

	user := auth.User{ID: uuid.NewString(), TenantID: tenantA, Roles: []string{"school_admin"},
		DataScope: map[string]any{"scope": "school", "school_id": schoolA}}
	scope, err := auth.ResolveDeclaredAccessScope(user)
	if err != nil {
		t.Fatal(err)
	}
	ctx = auth.WithAccessScope(auth.WithUser(ctx, user), scope)
	store := NewPostgresStore(db)
	for _, tc := range []struct {
		exam, question, grader string
		count                  int
	}{
		{examA, question, grader, 3},
		{"invalid", question, grader, 0},
		{examA, strings.ReplaceAll(question, "-", ""), grader, 0},
		{examA, question, strings.ReplaceAll(grader, "-", ""), 0},
	} {
		rows, err := store.ListObservations(ctx, tenantA, ObservationFilter{ExamID: tc.exam, QuestionID: tc.question, GraderID: tc.grader, Limit: 10})
		if err != nil || len(rows) != tc.count {
			t.Fatalf("observation filter %+v: got %d err=%v", tc, len(rows), err)
		}
	}
	handler := NewHandler(NewService(store, nil, nil), nil)
	first := readObservationPage(t, handler, ctx, "?limit=1")
	if got := observationIDs(first.Observations); !slices.Equal(got, []string{observationFixtureID(4)}) ||
		!first.HasMore || first.NextCursor != pagination.Encode(observedAt, observationFixtureID(4)) {
		t.Fatalf("first page = %+v", first)
	}
	follow := "?limit=2&cursor=" + url.QueryEscape(first.NextCursor)
	second := readObservationPage(t, handler, ctx, follow)
	if got := observationIDs(second.Observations); !slices.Equal(got, []string{observationFixtureID(2), observationFixtureID(1)}) ||
		second.HasMore || second.NextCursor != "" {
		t.Fatalf("second page = %+v", second)
	}
	foreign := readObservationPage(t, handler, ctx, follow+"&exam_id="+examB)
	if foreign.Observations == nil || len(foreign.Observations) != 0 || foreign.HasMore || foreign.NextCursor != "" {
		t.Fatalf("foreign school page = %+v", foreign)
	}
}

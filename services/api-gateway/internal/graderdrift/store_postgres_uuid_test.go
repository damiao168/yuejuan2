package graderdrift

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresGraderDriftUUIDFiltersPreserveMatches(t *testing.T) {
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
CREATE TEMP TABLE grader_quality_window (
  id uuid, tenant_id uuid, exam_id uuid, question_id uuid, grader_id uuid, window_size integer,
  window_start timestamptz, window_end timestamptz, sample_count integer, mean_error numeric,
  mae numeric, exact_agreement numeric, rubric_agreement numeric, severe_rate numeric,
  middle_score_sample_count integer, middle_score_mae numeric, middle_score_exact_agreement numeric,
  ewma_bias numeric, status text, computed_at timestamptz
);
CREATE TEMP TABLE grading_quality_incident (
  id uuid, tenant_id uuid, exam_id uuid, question_id uuid, grader_id uuid, source_window_id uuid,
  incident_type text, severity text, metric_snapshot_json jsonb, affected_range_json jsonb,
  status text, created_at timestamptz, resolved_at timestamptz
)`)
	if err != nil {
		t.Fatal(err)
	}
	const tenant = "a0000000-0000-0000-0000-000000000001"
	const otherTenant = "a0000000-0000-0000-0000-000000000002"
	const exam = "b0000000-0000-0000-0000-000000000003"
	const question = "c0000000-0000-0000-0000-000000000004"
	const grader = "d0000000-0000-0000-0000-000000000005"
	for _, rowTenant := range []string{tenant, otherTenant} {
		_, err = database.ExecContext(ctx, `INSERT INTO grader_quality_window VALUES ($1,$1,$2,$3,$4,1,now(),now(),1,0,0,1,NULL,0,0,NULL,NULL,NULL,'ok',now())`, rowTenant, exam, question, grader)
		if err != nil {
			t.Fatal(err)
		}
		_, err = database.ExecContext(ctx, `INSERT INTO grading_quality_incident VALUES ($1,$1,$2,$3,$4,$1,'bias','low','{}','{}','open',now(),NULL)`, rowTenant, exam, question, grader)
		if err != nil {
			t.Fatal(err)
		}
	}
	store := NewPostgresStore(database)
	for _, tc := range []struct {
		q        string
		warnings int
	}{{question, 1}, {"", 1}, {strings.ReplaceAll(question, "-", ""), 0}, {"bad", 0}} {
		counts, err := store.CountOpenIncidents(ctx, tenant, exam, tc.q)
		if err != nil || counts.OpenCritical != 0 || counts.OpenWarnings != tc.warnings {
			t.Fatalf("question %q: got %+v err=%v", tc.q, counts, err)
		}
	}
	for _, filter := range []struct {
		exam, question, grader string
		want                   int
	}{{exam, question, grader, 1}, {"", "", "", 1}, {exam, question, strings.ToUpper(grader), 0}, {"bad", "", "", 0}} {
		windows, err := store.ListWindows(ctx, tenant, WindowFilter{ExamID: filter.exam, QuestionID: filter.question, GraderID: filter.grader, Limit: 10})
		if err != nil || len(windows) != filter.want || len(windows) == 1 && windows[0].ID != tenant {
			t.Fatalf("windows with %+v returned %#v and %v", filter, windows, err)
		}
		incidents, err := store.ListIncidents(ctx, tenant, IncidentFilter{ExamID: filter.exam, QuestionID: filter.question, GraderID: filter.grader, Status: "open", Limit: 10})
		if err != nil || len(incidents) != filter.want || len(incidents) == 1 && incidents[0].ID != tenant {
			t.Fatalf("incidents with %+v returned %#v and %v", filter, incidents, err)
		}
	}
}

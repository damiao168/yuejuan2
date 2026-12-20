package paper

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"
	"time"
)

func TestPaperImportBlueprintReadRejectsPartialSections(t *testing.T) {
	failure := errors.New("blueprint cursor interrupted")
	for _, test := range []struct {
		name      string
		step      structureBatch37Step
		wantError bool
	}{
		{"empty blueprint", structureBatch37Step{}, false},
		{"query failure", structureBatch37Step{err: failure}, true},
		{"cursor failure before rows", structureBatch37Step{rowErr: failure}, true},
		{"cursor failure after valid row", structureBatch37Step{rows: [][]driver.Value{{"选择", "single_choice", int64(2), float64(3)}}, rowErr: failure}, true},
		{"scan failure after valid row", structureBatch37Step{rows: [][]driver.Value{{"选择", "single_choice", int64(2), float64(3)}, {"填空", "fill_blank", "invalid count", float64(2)}}}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			step := test.step
			step.kind, step.fragment, step.columns = "query", "FROM exam_blueprint_section", 4
			step.args = []driver.Value{"tenant", "exam"}
			store, script := openStructureBatch37Store(t, []structureBatch37Step{step})
			sections, err := paperImportBlueprintSections(t.Context(), store.db, "tenant", "exam")
			if (err != nil) != test.wantError || len(sections) != 0 || test.wantError && sections != nil {
				t.Fatalf("incomplete blueprint escaped: sections=%#v err=%v", sections, err)
			}
			if (step.err != nil || step.rowErr != nil) && !errors.Is(err, failure) {
				t.Fatalf("storage failure was replaced: %v", err)
			}
			assertStructureBatch37Script(t, script, "", nil)
		})
	}
}

func paperImportBlueprintCursorFailureSteps(failure error) []structureBatch37Step {
	return []structureBatch37Step{
		{kind: "query", fragment: "SELECT exam_id::text,total_score::float8", args: []driver.Value{"tenant", "import"}, columns: 2, rows: [][]driver.Value{{"exam", float64(8)}}},
		{kind: "query", fragment: "FROM exam_blueprint_section", args: []driver.Value{"tenant", "exam"}, columns: 4, rows: [][]driver.Value{{"选择", "single_choice", int64(2), float64(3)}}, rowErr: failure},
	}
}

func TestPaperImportBlueprintCursorFailureDoesNotProduceIssuesOrCompleteTask(t *testing.T) {
	failure := errors.New("blueprint cursor interrupted")
	for _, complete := range []bool{false, true} {
		t.Run(map[bool]string{false: "issues", true: "task completion"}[complete], func(t *testing.T) {
			steps := paperImportBlueprintCursorFailureSteps(failure)
			if complete {
				steps = append([]structureBatch37Step{{kind: "query", fragment: "SELECT q.question_no,q.question_type", args: []driver.Value{"tenant", "import"}, columns: 3}}, steps...)
			}
			store, script := openStructureBatch37Store(t, steps)
			var err error
			if complete {
				var job PaperImportJob
				job, err = store.CompletePaperImportParseTask(t.Context(), "tenant", "task", "lease", PaperImportRunBinding{ImportID: "import"}, PaperImportParseResult{}, 1)
				if job.ID != "" {
					t.Fatalf("failed blueprint returned completed job: %#v", job)
				}
				for _, event := range script.events {
					if event == "begin" {
						t.Fatal("failed blueprint reached task completion transaction")
					}
				}
			} else {
				var issues []PaperImportIssue
				issues, err = appendPaperImportBlueprintIssues(t.Context(), store.db, "tenant", "import", []QuestionCandidate{{QuestionType: "single_choice"}}, []PaperImportIssue{{Code: "BASE"}})
				if issues != nil {
					t.Fatalf("partial blueprint produced issues: %#v", issues)
				}
			}
			if !errors.Is(err, failure) {
				t.Fatalf("blueprint failure did not reach caller: %v", err)
			}
			assertStructureBatch37Script(t, script, "", nil)
		})
	}
}

func TestSavePaperImportReviewBlueprintCursorFailureRollsBackBeforeSave(t *testing.T) {
	failure := errors.New("blueprint cursor interrupted")
	now := time.Unix(1, 0).UTC()
	steps := []structureBatch37Step{
		{kind: "query", fragment: "SELECT q.question_no,q.question_type", args: []driver.Value{"tenant", "import"}, columns: 3},
		{kind: "query", fragment: "SELECT current_generation,status,updated_at", args: []driver.Value{"tenant", "import"}, columns: 3, rows: [][]driver.Value{{int64(1), "review_required", now}}},
		{kind: "query", fragment: "FROM paper_import_job WHERE", args: []driver.Value{"tenant", "import"}, columns: 15, rows: [][]driver.Value{{"import", "tenant", "exam", "paper", "", "", "review_required", "mathematics", []byte(`[]`), []byte(`[]`), "", "actor", now, now, nil}}},
		{kind: "query", fragment: "SELECT j.current_generation,j.source_revision", args: []driver.Value{"tenant", "import"}, columns: 9, rows: [][]driver.Value{{int64(1), "revision", "", nil, "", "", []byte(`{}`), "", []byte(`{}`)}}},
		{kind: "query", fragment: "SELECT question_candidates,answer_candidates", args: []driver.Value{"tenant", "import"}, columns: 7, rows: [][]driver.Value{{[]byte(`[]`), []byte(`[]`), []byte(`[]`), []byte(`[]`), []byte(`[]`), []byte(`{}`), int64(0)}}},
		{kind: "query", fragment: "FROM paper_import_source s JOIN file_asset f", args: []driver.Value{"tenant", "import"}, columns: 10},
		{kind: "query", fragment: "SELECT total_score::float8 FROM exam", args: []driver.Value{"tenant", "exam"}, columns: 1, rows: [][]driver.Value{{float64(8)}}},
		{kind: "query", fragment: "SELECT id::text,question_no,question_type", args: []driver.Value{"tenant", "exam"}, columns: 5},
	}
	steps = append(steps, paperImportBlueprintCursorFailureSteps(failure)...)
	store, script := openStructureBatch37Store(t, steps)
	// 核对持有事务连接时限制连接池为一条，蓝图仍应能读到注入故障并触发回滚。
	store.db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	job, err := store.SavePaperImportReview(ctx, "tenant", "import", "actor", ReviewPaperImportInput{ExpectedGeneration: 1, ExpectedUpdatedAt: now.Format(time.RFC3339Nano)})
	if !errors.Is(err, failure) || job.ID != "" {
		t.Fatalf("review hid blueprint error: job=%#v err=%v", job, err)
	}
	assertStructureBatch37Script(t, script, "rollback", nil)
}

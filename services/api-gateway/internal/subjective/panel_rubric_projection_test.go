package subjective

import (
	"errors"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/grading"
	"edugrade-enterprise/services/api-gateway/internal/paper"
)

func TestProjectPanelRubricScoreUsesFrozenCents(t *testing.T) {
	output := AdapterOutput{
		SuggestedScore: 20,
		MatchedPoints: []grading.PointResult{
			{Code: "formula", Score: 13},
			{Code: "calculation", Score: -4},
		},
	}
	rubric := paper.Rubric{Points: []paper.RubricPoint{
		{ID: "formula", Score: 0.1}, {ID: "calculation", Score: 0.2},
	}}
	if err := ProjectPanelRubricScore(&output, rubric); err != nil {
		t.Fatal(err)
	}
	if output.SuggestedScore != 0.3 || output.MatchedPoints[0].Score != 0.1 || output.MatchedPoints[1].Score != 0.2 {
		t.Fatalf("expected exact cent scores derived from the frozen rubric, got %+v", output)
	}
}

func TestProjectPanelRubricScoreRejectsInvalidPointsWithoutMutatingOutput(t *testing.T) {
	for _, tc := range []struct {
		name       string
		secondCode string
		secondRule paper.RubricPoint
		missing    []grading.PointResult
	}{
		{"duplicate model point", "formula", paper.RubricPoint{ID: "calculation", Score: 1}, nil},
		{"unknown model point", "foreign", paper.RubricPoint{ID: "calculation", Score: 1}, nil},
		{"duplicate frozen point", "calculation", paper.RubricPoint{ID: "formula", Score: 1}, nil},
		{"sub-cent frozen weight", "calculation", paper.RubricPoint{ID: "calculation", Score: 0.001}, nil},
		{"matched and missing overlap", "calculation", paper.RubricPoint{ID: "calculation", Score: 1}, []grading.PointResult{{Code: "formula"}}},
		{"duplicate missing point", "calculation", paper.RubricPoint{ID: "calculation", Score: 1}, []grading.PointResult{{Code: "units"}, {Code: "units"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := AdapterOutput{
				SuggestedScore: 20,
				MatchedPoints: []grading.PointResult{
					{Code: "formula", Score: 13},
					{Code: tc.secondCode, Score: 7},
				},
				MissingPoints: tc.missing,
			}
			rubric := paper.Rubric{Points: []paper.RubricPoint{{ID: "formula", Score: 1}, tc.secondRule, {ID: "units", Score: 1}}}
			if err := ProjectPanelRubricScore(&output, rubric); !errors.Is(err, ErrInvalidModelOutput) {
				t.Fatalf("invalid scoring input must be rejected, got %v", err)
			}
			if output.SuggestedScore != 20 || output.MatchedPoints[0].Score != 13 || output.MatchedPoints[1].Score != 7 {
				t.Fatalf("failed projection must keep the original output intact, got %+v", output)
			}
		})
	}
}

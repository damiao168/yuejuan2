package gradingevidence

import (
	"math"
	"slices"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/grading"
	"edugrade-enterprise/services/api-gateway/internal/paper"
)

func TestCheckRubricRejectsInvalidAwards(t *testing.T) {
	points := []paper.RubricPoint{{ID: "formula", Score: 0.3}, {ID: "units", Score: 0.2}}
	for _, tc := range []struct {
		name      string
		matched   []grading.PointResult
		missing   []grading.PointResult
		suggested float64
		want      string
	}{
		{"exact cents and complete coverage", []grading.PointResult{{Code: "formula", Score: 0.1}, {Code: "units", Score: 0.2}}, nil, 0.3, ""},
		{"missing score never contributes to total", []grading.PointResult{{Code: "formula", Score: 0.3}}, []grading.PointResult{{Code: "units", Score: 0.2}}, 0.3, ""},
		{"over award", []grading.PointResult{{Code: "formula", Score: 0.4}}, []grading.PointResult{{Code: "units"}}, 0.4, "rubric_point_score_exceeds_max"},
		{"opposite signs cancel", []grading.PointResult{{Code: "formula", Score: 0.3}, {Code: "units", Score: -0.1}}, nil, 0.2, "invalid_rubric_point_score"},
		{"repeated awarded point", []grading.PointResult{{Code: "formula", Score: 0.1}, {Code: "formula", Score: 0.1}}, []grading.PointResult{{Code: "units"}}, 0.2, "rubric_point_duplicate"},
		{"repeated missing point", []grading.PointResult{{Code: "formula", Score: 0.3}}, []grading.PointResult{{Code: "units"}, {Code: "units"}}, 0.3, "rubric_point_duplicate"},
		{"same point awarded and missing", []grading.PointResult{{Code: "formula", Score: 0.3}}, []grading.PointResult{{Code: "formula"}, {Code: "units"}}, 0.3, "rubric_point_duplicate"},
		{"non-finite award", []grading.PointResult{{Code: "formula", Score: math.NaN()}}, []grading.PointResult{{Code: "units"}}, 0, "invalid_rubric_point_score"},
		{"sub-cent award", []grading.PointResult{{Code: "formula", Score: 0.100001}}, []grading.PointResult{{Code: "units"}}, 0.1, "invalid_rubric_point_score"},
		{"rubric point absent", []grading.PointResult{{Code: "formula", Score: 0.3}}, nil, 0.3, "rubric_coverage_incomplete"},
		{"known sums differ by one cent", []grading.PointResult{{Code: "formula", Score: 0.3}}, []grading.PointResult{{Code: "units"}}, 0.29, "matched_score_mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issues := CheckRubric(points, tc.matched, tc.missing, tc.suggested, true)
			if tc.want == "" {
				if len(issues) != 0 {
					t.Fatalf("valid awards rejected: %#v", issues)
				}
				return
			}
			if !slices.ContainsFunc(issues, func(issue RubricIssue) bool { return issue.Code == tc.want }) {
				t.Fatalf("expected %s, got %#v", tc.want, issues)
			}
		})
	}
}

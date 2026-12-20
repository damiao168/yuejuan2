package subjective_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/evidence"
	"edugrade-enterprise/services/api-gateway/internal/grading"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/subjective"
)

func TestSharedScoreRulesThroughGradeAndEvidenceHandlers(t *testing.T) {
	p1 := grading.PointResult{Code: "p1", Score: 0.1, EvidenceIDs: []string{"e-0"}}
	p2 := grading.PointResult{Code: "p2", Score: 0.2, EvidenceIDs: []string{"e-1"}}
	missed := grading.PointResult{Code: "p2", Score: 0.2, Reason: "未保留单位"}
	for _, tc := range []struct {
		name      string
		suggested float64
		matched   []grading.PointResult
		missing   []grading.PointResult
		issue     string
	}{
		{"exact cents", 0.3, []grading.PointResult{p1, p2}, nil, ""},
		{"missing weight is never awarded", 0.1, []grading.PointResult{p1}, []grading.PointResult{missed}, ""},
		{"zero award with matched evidence", 0, []grading.PointResult{{Code: "p1", EvidenceIDs: p1.EvidenceIDs}}, []grading.PointResult{missed}, ""},
		{"negative total", -0.01, []grading.PointResult{p1, p2}, nil, "negative_suggested_score"},
		{"NaN total", math.NaN(), []grading.PointResult{p1, p2}, nil, "invalid_suggested_score"},
		{"infinite total", math.Inf(1), []grading.PointResult{p1, p2}, nil, "invalid_suggested_score"},
		{"over maximum", 0.31, []grading.PointResult{p1, p2}, nil, "score_exceeds_max"},
		{"one point exceeds its own maximum", 0.11, []grading.PointResult{{Code: "p1", Score: 0.11, EvidenceIDs: p1.EvidenceIDs}}, []grading.PointResult{missed}, "rubric_point_score_exceeds_max"},
		{"negative award cancels a valid award", 0.09, []grading.PointResult{p1, {Code: "p2", Score: -0.01, EvidenceIDs: p2.EvidenceIDs}}, nil, "invalid_rubric_point_score"},
		{"non-finite award", 0.1, []grading.PointResult{p1, {Code: "p2", Score: math.Inf(-1), EvidenceIDs: p2.EvidenceIDs}}, nil, "invalid_rubric_point_score"},
		{"duplicate awards", 0.2, []grading.PointResult{p1, p1}, []grading.PointResult{missed}, "rubric_point_duplicate"},
		{"duplicate missing", 0.1, []grading.PointResult{p1}, []grading.PointResult{missed, missed}, "rubric_point_duplicate"},
		{"same point both matched and missing", 0.3, []grading.PointResult{p1, p2}, []grading.PointResult{missed}, "rubric_point_duplicate"},
		{"sub-cent total within old tolerance", 0.299999999, []grading.PointResult{p1, p2}, nil, "invalid_suggested_score"},
		{"sub-cent award within old tolerance", 0.3, []grading.PointResult{{Code: "p1", Score: 0.099999999, EvidenceIDs: p1.EvidenceIDs}, p2}, nil, "invalid_rubric_point_score"},
		{"one cent mismatch", 0.29, []grading.PointResult{p1, p2}, nil, "matched_score_mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const segment = "segment-1"
			ctx := subjectiveContext("short_answer", 0.3, "先写计算式，再标明单位。", nil)
			ctx.Rubric.Points = []paper.RubricPoint{{ID: "p1", Score: 0.1}, {ID: "p2", Score: 0.2}}
			quote := make([]grading.Evidence, 0, len(tc.matched))
			for index, point := range tc.matched {
				quote = append(quote, grading.Evidence{
					Type: "answer_text", EvidenceID: fmt.Sprintf("e-%d", index), RubricPointID: point.Code,
					AnswerSegment: segment, AnswerText: ctx.AnswerText, Location: "answer_text",
				})
			}

			// 让正常主观结算和事后诊断分别读取同一组评分事实。诊断入口读取存量，
			// 因此失败案例传入原始分项，不能用主观结算已丢弃无效分项的失败记录代替。
			subjectiveStore := subjective.NewMemoryStore()
			subjectiveStore.AddContext(tenantID, segment, ctx)
			adapter := scoringKernelAdapter{score: tc.suggested, matched: tc.matched, missing: tc.missing, evidence: quote}
			graded := callSubjectiveRequest(t, subjective.NewHandler(subjectiveStore, adapter, nil), segment, `{}`)
			var gradeBody struct {
				Grade subjective.Grade `json:"grade"`
			}
			if err := json.Unmarshal(graded.Body.Bytes(), &gradeBody); graded.Code != http.StatusCreated || err != nil {
				t.Fatalf("unexpected grading response: %d %s (%v)", graded.Code, graded.Body, err)
			}

			evidenceStore := evidence.NewMemoryStore()
			evidenceStore.AddContext(tenantID, "grade-1", evidence.Context{
				Grade: evidence.Grade{SuggestedScore: tc.suggested, MaxScore: ctx.Question.Score, Status: "succeeded",
					MatchedPoints: tc.matched, MissingPoints: tc.missing, Evidence: quote},
				AnswerText: ctx.AnswerText, Rubric: ctx.Rubric,
			})
			req := httptest.NewRequest(http.MethodPost, "/api/v1/ai-grades/grade-1/verify-evidence", nil)
			req.SetPathValue("id", "grade-1")
			req = req.WithContext(auth.WithUser(req.Context(), auth.User{ID: userID, TenantID: tenantID}))
			verified := httptest.NewRecorder()
			evidence.NewHandler(evidenceStore, evidence.NewEngine(), nil).Verify(verified, req)
			var verifyBody struct {
				Job evidence.AgentJob `json:"job"`
			}
			if err := json.Unmarshal(verified.Body.Bytes(), &verifyBody); verified.Code != http.StatusCreated || err != nil {
				t.Fatalf("unexpected verification response: %d %s (%v)", verified.Code, verified.Body, err)
			}
			grade, job := gradeBody.Grade, verifyBody.Job
			if tc.issue == "" {
				if grade.Status != "succeeded" || grade.SuggestedScore != tc.suggested || job.Status != "passed" || !job.Result.Passed {
					t.Fatalf("valid score or evidence rejected: grade=%s, job=%s", graded.Body, verified.Body)
				}
				return
			}
			if grade.Status != "failed" || grade.SuggestedScore != 0 || !grade.NeedsHumanReview || len(grade.MatchedPoints) != 0 ||
				!slices.Contains(grade.RiskFlags, "invalid_model_output") {
				t.Fatalf("invalid model output escaped settlement: %s", graded.Body)
			}
			if job.Status != "failed" || !job.NeedsHumanReview || job.Result.Passed ||
				!slices.ContainsFunc(job.Result.Failed, func(issue evidence.Issue) bool { return issue.Code == tc.issue }) {
				t.Fatalf("expected verification issue %s and review, got %s", tc.issue, verified.Body)
			}
		})
	}
}

type scoringKernelAdapter struct {
	score            float64
	matched, missing []grading.PointResult
	evidence         []grading.Evidence
}

func (scoringKernelAdapter) Name() string { return "scoring-kernel-test" }

func (a scoringKernelAdapter) Grade(ctx context.Context, input subjective.AdapterInput) (subjective.AdapterOutput, error) {
	output, err := (fixedAdapter{}).Grade(ctx, input)
	output.SuggestedScore, output.MatchedPoints, output.MissingPoints, output.Evidence = a.score, a.matched, a.missing, a.evidence
	return output, err
}

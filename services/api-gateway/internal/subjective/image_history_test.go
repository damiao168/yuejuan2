package subjective

import (
	"encoding/json"
	"testing"
)

func TestVerifyHistoricalImagePanelReplaysAggregateAndStoredRoleFacts(t *testing.T) {
	value, policy, output := imagePanelFixture(t, "dual_conditional_arbiter", map[string]float64{"primary_a": 6, "primary_b": 12, "arbiter": 12})
	value.AssessmentSnapshot.ID = "original-snapshot"
	value.AIPlan.DecisionConfig.TeacherAllowedDiffPoints = floatPtr(7.2)
	if err := settleImagePanelOutput(value, policy, &output); err != nil {
		t.Fatal(err)
	}
	stored := successfulGrade(value, policy, "run", output)
	data, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		tamper func(*Grade)
	}{
		{name: "aggregate differs from displayed role without failing replay"},
		{name: "overwritten aggregate", tamper: func(grade *Grade) { grade.SuggestedScore = 6 }},
		{name: "missing parent box", tamper: func(grade *Grade) { grade.Evidence[0].BBox = nil }},
		{name: "tampered role points", tamper: func(grade *Grade) {
			panel := grade.RawOutput["panel_execution"].(map[string]any)
			role := panel["role_results"].([]any)[0].(map[string]any)["output"].(map[string]any)
			role["matched_points"].([]any)[0].(map[string]any)["score"] = 7.0
			role["suggested_score"] = 7.0
		}},
		{name: "modified raw decision", tamper: func(grade *Grade) {
			grade.RawOutput["panel_execution"].(map[string]any)["decision"] = "primary_consensus"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var grade Grade
			if err := json.Unmarshal(data, &grade); err != nil {
				t.Fatal(err)
			}
			if tc.tamper != nil {
				tc.tamper(&grade)
			}
			err := VerifyHistoricalImageGrade(value, grade)
			if tc.tamper == nil && (err != nil || grade.SuggestedScore != 11 || grade.MatchedPoints[0].Score != 6) {
				t.Fatalf("expected reproducible aggregate 11 and displayed candidate 6, got %v", err)
			}
			if tc.tamper != nil && err == nil {
				t.Fatal("altered historical evidence passed verification")
			}
		})
	}
}

func TestVerifyHistoricalImageGradeAcceptsBoundBlankWithoutAwardEvidence(t *testing.T) {
	value, policy, output := imagePanelFixture(t, "single", map[string]float64{"single": 0})
	value.AssessmentSnapshot.ID = "original-snapshot"
	value.Observation.Members[0].Presence = "blank"
	value.Observation.Members[0].Answer = nil
	if err := settleImagePanelOutput(value, policy, &output); err != nil {
		t.Fatal(err)
	}
	stored := successfulGrade(value, policy, "run", output)
	if len(stored.Evidence) != 0 || stored.SuggestedScore != 0 {
		t.Fatalf("unexpected written grade: %#v", stored)
	}
	if err := VerifyHistoricalImageGrade(value, stored); err != nil {
		t.Fatalf("bound blank input should verify the zero result: %v", err)
	}
}

func TestVerifyHistoricalImageWithoutPanelUsesBoundSnapshot(t *testing.T) {
	value, policy, panel := imagePanelFixture(t, "single", map[string]float64{"single": 6})
	value.AssessmentSnapshot.ID = "historical-question-snapshot"
	value.AIPlan = nil
	output := panel.PanelExecution.RoleResults[0].Output
	output.RequestID = "original-single-request"
	if err := projectImageJudgments(output, AdapterInput{
		SegmentID: value.SegmentID, Question: value.Question, Rubric: value.Rubric,
		CropSHA256: value.CropSHA256, Observation: value.Observation,
	}); err != nil {
		t.Fatal(err)
	}
	output.RawOutput = imageRawOutput(value, output.ImageJudgments, policy.PromptVersion)
	grade := successfulGrade(value, policy, "single-run", *output)
	if err := VerifyHistoricalImageGrade(value, grade); err != nil || grade.SuggestedScore != 6 {
		t.Fatalf("bound single grade should reproduce the score, got %v", err)
	}
	grade.RawOutput["assessment_snapshot_id"] = "newer-question-snapshot"
	if err := VerifyHistoricalImageGrade(value, grade); err == nil {
		t.Fatal("grade was allowed to switch to a newer assessment snapshot")
	}
}

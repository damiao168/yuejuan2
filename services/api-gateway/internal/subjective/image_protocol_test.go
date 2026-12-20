package subjective

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/observability"
	"edugrade-enterprise/services/api-gateway/internal/paper"
)

func imageTestObservation(questionID, hash string) StudentObservation {
	return StudentObservation{SchemaVersion: ImageProtocolVersion, InputVersionID: "input-frozen", CropSHA256: hash, PromptVersion: ImageObservationPromptVersion, Members: []ObservedMember{{QuestionID: questionID, Presence: "present", Association: "matched", Confidence: .97, Answer: &ObservedAnswer{Type: "latex", Value: "-1/2 m"}, Evidence: []ObservationEvidence{{EvidenceID: "student-step", Text: "-1/2 m", BBox: []float64{.1, .2, .3, .1}}}}}}
}

func TestImageObservationReusesKnownPromptVersionsWithInputBinding(t *testing.T) {
	members := []ObservationMember{{QuestionID: "q1"}}
	for _, version := range []string{"student-observation-v3-20261021", "student-observation-v3-20261021-r2", ImageObservationPromptVersion, "unrecognized-version"} {
		observation := imageTestObservation("q1", "crop-hash")
		observation.PromptVersion = version
		err := ValidateStudentObservation(observation, "input-frozen", "crop-hash", members)
		if (err == nil) != (version != "unrecognized-version") {
			t.Fatalf("unexpected version compatibility: %s %v", version, err)
		}
		if ValidateStudentObservation(observation, "other-input", "crop-hash", members) == nil {
			t.Fatal("prompt compatibility bypassed input binding")
		}
	}
}

func TestImageGradeWithoutOCRSendsActualPNGAndUsesFrozenStudentEvidence(t *testing.T) {
	crop := validResolvedActiveCrop(t)
	model := &ImageModelConfig{AdapterType: "openai_compatible", ProviderKey: "fixture", BaseURL: "https://fixture.invalid/v1", APIKey: "private-test-credential", ModelName: "fixture-vision", ModelVersion: "vision-v1", ConfigRevision: "config-revision-1"}
	observation := imageTestObservation("q1", crop.SHA256)
	observation.ModelBinding = imageModelBinding(model)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/grading/grade-image-v3" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		var request imageAgentRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		data, _ := base64.StdEncoding.DecodeString(request.StudentImage.Data)
		if request.InputMode != "image" || request.AnswerText != "" || string(data) != string(crop.Data) || request.Observation == nil {
			t.Errorf("image-only request lost actual image or observation")
		}
		if request.FrozenReference.StandardAnswer != "teacher-reference" {
			t.Error("comparison did not receive frozen reference")
		}
		_ = json.NewEncoder(w).Encode(imageAgentResponse{SchemaVersion: ImageProtocolVersion, RequestID: request.RequestID, Observation: observation, Judgments: []ImageCriterionJudgment{{CriterionID: "p1", Status: "supported", EvidenceIDs: []string{"student-step"}, Reason: "学生保留了负号和单位"}}, StudentFeedback: "请核对结果", TeacherNote: "仅作建议", ModelVersion: "vision-v1", PromptVersion: ImageComparisonPromptVersion, RubricVersion: "rubric-v1", NeedsHumanReview: true, Telemetry: gradingAgentTelemetry{Adapter: "openai_compatible", Provider: "fixture", Deployment: "config-revision-1", Region: "managed", Attempts: 1}})
	}))
	defer server.Close()
	metrics := observability.NewRegistry()
	adapter := NewHTTPAdapter(HTTPAdapterConfig{BaseURL: server.URL, Token: strings.Repeat("t", 32), ModelVersion: "vision-v1", PromptVersion: ImageComparisonPromptVersion, AdapterType: "openai_compatible", ProviderKey: "fixture", DeploymentKey: "config-revision-1", DeploymentRegion: "managed", RequestObserver: metrics})
	input := AdapterInput{RequestID: "image-request-1", SegmentID: "segment1", InputVersionID: "input-frozen", CropSHA256: crop.SHA256, Question: paper.Question{ID: "q1", QuestionType: "calculation", Score: 3}, Rubric: paper.Rubric{ID: "rubric1", Version: "rubric-v1", MaxScore: 3, Points: []paper.RubricPoint{{ID: "p1", Score: 3}}}, ActiveCrop: &crop, Observation: &observation, ImageModel: model, ModelPolicy: adapter.Policy(), ReferenceContext: &GradingReferenceContext{StandardAnswer: "teacher-reference"}}
	output, err := adapter.Grade(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	value := Context{SegmentID: input.SegmentID, InputVersionID: input.InputVersionID, CropSHA256: input.CropSHA256, Question: input.Question, Rubric: input.Rubric, Observation: &observation}
	if err := ValidateOutput(output, value); err != nil {
		t.Fatalf("image evidence rejected: %v", err)
	}
	if output.SuggestedScore != 3 || !output.NeedsHumanReview || output.Evidence[0].Type != "observation" {
		t.Fatalf("unexpected suggestion %+v", output)
	}
	wrongRubric := input
	wrongRubric.Rubric.Version = "rubric-newer"
	if _, err := adapter.Grade(context.Background(), wrongRubric); err == nil {
		t.Fatal("agent response used a different rubric but was accepted")
	}
	unconfigured := *adapter
	unconfigured.baseURL = ""
	if _, err := unconfigured.Grade(context.Background(), input); err == nil {
		t.Fatal("grading without an agent URL unexpectedly succeeded")
	}
	scrape := httptest.NewRecorder()
	metrics.ServeHTTP(scrape, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	for _, outcome := range []string{"success", "error"} {
		want := `edugrade_ai_grading_requests_total{ai_contract_version="v3",outcome="` + outcome + `"} 1`
		if !strings.Contains(scrape.Body.String(), want+"\n") {
			t.Fatalf("expected one v3 %s after a remote call, got %s", outcome, scrape.Body.String())
		}
	}
	// 外部 worker 即使伪造高分和采分点，也只能按冻结观察与分类重新结算。
	output.SuggestedScore = 999
	output.MatchedPoints[0].Score = 999
	pipeline := NewGradeSettlementPipeline(nil, nil)
	if err := pipeline.Settle(context.Background(), GradeSettlementInput{Context: value, Policy: adapter.Policy()}, &output); err != nil {
		t.Fatal(err)
	}
	if output.SuggestedScore != 3 {
		t.Fatal("worker numeric score bypassed rubric")
	}
	output.ImageJudgments[0].EvidenceIDs = []string{"teacher-reference"}
	if err := pipeline.Settle(context.Background(), GradeSettlementInput{Context: value, Policy: adapter.Policy()}, &output); err == nil {
		t.Fatal("teacher evidence accepted as student work")
	}
}

func TestImageProjectionChecksAllFrozenRubricWeightsInCents(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		maximum, first, second float64
		valid                  bool
	}{
		{"exact weight total", 0.3, 0.1, 0.2, true},
		{"partial weight total", 0.4, 0.1, 0.2, true},
		{"weights exceed question maximum", 0.3, 0.1, 0.21, false},
		{"sub-cent in an unawarded weight", 0.3, 0.1, 0.199999999, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observation := imageTestObservation("q1", "crop-hash")
			input := AdapterInput{Question: paper.Question{ID: "q1", Score: tc.maximum},
				Rubric: paper.Rubric{Points: []paper.RubricPoint{{ID: "p1", Score: tc.first}, {ID: "p2", Score: tc.second}}}}
			output := AdapterOutput{Observation: &observation, ImageJudgments: []ImageCriterionJudgment{
				{CriterionID: "p1", Status: "supported", Reason: "计算列式正确", EvidenceIDs: []string{"student-step"}},
				{CriterionID: "p2", Status: "uncertain", Reason: "单位不清楚"},
			}}
			err := projectImageJudgments(&output, input)
			if !tc.valid {
				if !errors.Is(err, ErrInvalidModelOutput) {
					t.Fatalf("invalid frozen weights reached projection: %v", err)
				}
				return
			}
			if err != nil || output.SuggestedScore != tc.first || len(output.MissingPoints) != 1 || output.MissingPoints[0].Score != tc.second {
				t.Fatalf("partial award or unawarded weight changed: %#v, err=%v", output, err)
			}
		})
	}
}

func TestGroupObservationKeepsBlankUnreadableAndUnresolvedDistinct(t *testing.T) {
	observation := imageTestObservation("q12", "crop-hash")
	observation.Members = append(observation.Members, ObservedMember{QuestionID: "q13", Presence: "blank", Association: "matched", Confidence: .99, Evidence: []ObservationEvidence{{EvidenceID: "blank-region", BBox: []float64{.1, .4, .3, .1}}}}, ObservedMember{QuestionID: "q14", Presence: "uncertain", Association: "unresolved", Confidence: .2})
	members := []ObservationMember{{QuestionID: "q12"}, {QuestionID: "q13"}, {QuestionID: "q14"}}
	if err := ValidateStudentObservation(observation, "input-frozen", "crop-hash", members); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStudentObservation(observation, "input-frozen", "changed-crop", members); err == nil {
		t.Fatal("stale crop accepted")
	}
	observation.Members[1].Evidence = nil
	if err := ValidateStudentObservation(observation, "input-frozen", "crop-hash", members); err == nil {
		t.Fatal("empty output was promoted to blank")
	}
	observation.Members[1].Presence = "unreadable"
	if err := ValidateStudentObservation(observation, "input-frozen", "crop-hash", members); err != nil {
		t.Fatal(err)
	}
	observation.Members[1].Evidence = []ObservationEvidence{observation.Members[0].Evidence[0]}
	if err := ValidateStudentObservation(observation, "input-frozen", "crop-hash", members); err == nil {
		t.Fatal("shared evidence identity accepted for two answers")
	}
}

func TestImageModelResolverNeverFallsBackToLocalAndDoesNotPersistCredential(t *testing.T) {
	handler := NewHandler(nil, NewHTTPAdapter(HTTPAdapterConfig{ModelVersion: "local-text"}), nil)
	if _, _, err := handler.imageAdapter(context.Background(), "school"); err == nil {
		t.Fatal("local text fallback enabled")
	}
	model := &ImageModelConfig{AdapterType: "openai_compatible", ProviderKey: "fixture", BaseURL: "https://fixture.invalid/v1", APIKey: "private-secret", ModelName: "visual", ModelVersion: "visual-v1", ConfigRevision: "revision1"}
	handler.WithImageModelResolver(func(context.Context, string) (*ImageModelConfig, error) { return model, nil })
	adapter, selected, err := handler.imageAdapter(context.Background(), "school")
	if err != nil || adapter.Policy().ModelVersion != "visual-v1" {
		t.Fatal("selected school model was not used")
	}
	raw, _ := json.Marshal(AdapterInput{ImageModel: selected})
	if strings.Contains(string(raw), "private-secret") {
		t.Fatal("credential entered persistent input JSON")
	}
	old := imageModelBinding(model)
	model.APIKey = "rotated-secret"
	if imageModelBinding(model) != old {
		t.Fatal("credential bytes must not become artifact identity")
	}
	model.ConfigRevision = "revision2"
	if imageModelBinding(model) == old {
		t.Fatal("config revision change failed to invalidate image model binding")
	}
}

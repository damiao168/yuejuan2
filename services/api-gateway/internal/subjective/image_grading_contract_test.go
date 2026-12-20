package subjective

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/paper"
)

func TestImageGradingWireContract(t *testing.T) {
	for _, reuseObservation := range []bool{true, false} {
		name := "saved_observation_independent_reviewer"
		if !reuseObservation {
			name = "observe_during_grade_legacy_prompt"
		}
		t.Run(name, func(t *testing.T) {
			request := imageGradingContractObject(t, "fixtures/grade-request.json")
			response := imageGradingContractObject(t, "fixtures/grade-response.json")
			if !reuseObservation {
				delete(request, "observation")
				delete(request, "observation_source_binding")
				delete(request, "frozen_reference")
				delete(request, "agent_role")
				request["input_mode"], request["answer_text"] = "image", " "
				request["model_policy"].(map[string]any)["prompt_version"] = ImageComparisonPromptVersion
				response["prompt_version"] = ImageComparisonPromptVersion
				observation := response["observation"].(map[string]any)
				observation["prompt_version"] = ImageObservationPromptVersion
				var model ImageModelConfig
				imageGradingContractDecode(t, request["managed_model"], &model)
				observation["model_binding"] = imageModelBinding(&model)
				telemetry := response["telemetry"].(map[string]any)
				telemetry["attempts"] = float64(2)
				telemetry["usage"] = map[string]any{"input_tokens": float64(6), "output_tokens": float64(4), "total_tokens": float64(10)}
				diagnostics := telemetry["execution_diagnostics"].(map[string]any)
				diagnostics["attempts"], diagnostics["provider_request_count"], diagnostics["usage"] = float64(2), float64(2), telemetry["usage"]
			}
			input := imageGradingContractInput(t, request)
			if reuseObservation && input.Observation.ModelBinding == imageModelBinding(input.ImageModel) {
				t.Fatal("fixture must cover an independent grading model reusing the original observation")
			}
			adapter, closeServer := imageGradingContractAdapter(t, request, response, input)
			defer closeServer()
			output, err := adapter.Grade(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			// 响应只提供分类；建议分必须由网关按冻结量规重建，且仍需教师确认。
			if output.SuggestedScore != 1.5 || !output.NeedsHumanReview || output.DeliveryMode != "teacher_suggestion" || len(output.MatchedPoints) != 1 || len(output.MissingPoints) != 2 {
				t.Fatalf("unexpected grading projection: %+v", output)
			}
			var expectedObservation StudentObservation
			imageGradingContractDecode(t, response["observation"], &expectedObservation)
			if !reflect.DeepEqual(output.Observation, &expectedObservation) || len(output.Evidence) != 1 || output.Evidence[0].Type != "observation" {
				t.Fatal("gateway changed the saved observation or lost student evidence")
			}
		})
	}
}

func TestImageGradingWireContractRejectsUnsafeResponse(t *testing.T) {
	for name, mutate := range map[string]func(map[string]any){
		"numeric_score":    func(response map[string]any) { response["suggested_score"] = 3 },
		"review_disabled":  func(response map[string]any) { response["needs_human_review"] = false },
		"different_rubric": func(response map[string]any) { response["rubric_version"] = "changed-rubric" },
		"different_prompt": func(response map[string]any) { response["prompt_version"] = ImageComparisonPromptVersion },
		"different_source": func(response map[string]any) {
			response["observation"].(map[string]any)["model_binding"] = strings.Repeat("0", 64)
		},
		"missing_criterion": func(response map[string]any) { response["judgments"] = response["judgments"].([]any)[:1] },
		"teacher_evidence": func(response map[string]any) {
			response["judgments"].([]any)[0].(map[string]any)["evidence_ids"] = []any{"teacher-reference"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			request := imageGradingContractObject(t, "fixtures/grade-request.json")
			response := imageGradingContractObject(t, "fixtures/grade-response.json")
			mutate(response)
			input := imageGradingContractInput(t, request)
			adapter, closeServer := imageGradingContractAdapter(t, request, response, input)
			defer closeServer()
			if _, err := adapter.Grade(t.Context(), input); err == nil {
				t.Fatal("gateway accepted a response outside the frozen grading boundary")
			}
		})
	}
}

func imageGradingContractAdapter(t *testing.T, request, response map[string]any, input AdapterInput) (*HTTPAdapter, func()) {
	t.Helper()
	metadata := imageGradingContractObject(t, "contract.json")
	operation := metadata["operations"].(map[string]any)["grade"].(map[string]any)
	// 真实适配器序列化请求；Python HTTP 回归读取同一对样本，防止两端各自维护一份宽松替身。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var actual map[string]any
		if err := json.NewDecoder(r.Body).Decode(&actual); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method != operation["method"] || r.URL.Path != operation["path"] || actual["schema_version"] != metadata["schema_version"] ||
			r.Header.Get("Idempotency-Key") != input.RequestID || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("t", 32) ||
			r.Header.Get("Content-Type") != "application/json" || !reflect.DeepEqual(actual, request) {
			t.Error("gateway grading request differs from the shared wire contract")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Error(err)
		}
	}))
	model := input.ImageModel
	adapter := NewHTTPAdapter(HTTPAdapterConfig{BaseURL: server.URL, Token: strings.Repeat("t", 32),
		ModelVersion: input.ModelPolicy.ModelVersion, PromptVersion: input.ModelPolicy.PromptVersion, MinConfidence: input.ModelPolicy.MinConfidence,
		AdapterType: model.AdapterType, ProviderKey: model.ProviderKey, DeploymentKey: model.ConfigRevision, DeploymentRegion: "managed"})
	return adapter, server.Close
}

func imageGradingContractInput(t *testing.T, request map[string]any) AdapterInput {
	t.Helper()
	var fixture imageAgentRequest
	var rubric paper.Rubric
	imageGradingContractDecode(t, request, &fixture)
	imageGradingContractDecode(t, request["rubric"], &rubric)
	data, err := base64.StdEncoding.DecodeString(fixture.StudentImage.Data)
	if err != nil {
		t.Fatal(err)
	}
	member := fixture.Members[0]
	return AdapterInput{RequestID: fixture.RequestID, SegmentID: "synthetic-segment", InputVersionID: fixture.InputVersionID,
		CropSHA256: fixture.StudentImage.SHA256, AgentRole: fixture.AgentRole, AnswerText: fixture.AnswerText,
		Question: paper.Question{ID: member.QuestionID, QuestionNo: member.QuestionNo, QuestionType: member.QuestionType, Stem: member.QuestionText, Score: rubric.MaxScore},
		Rubric:   rubric, ModelPolicy: fixture.ModelPolicy, ImageModel: fixture.ManagedModel, Observation: fixture.Observation, ReferenceContext: fixture.FrozenReference,
		ActiveCrop: &ResolvedActiveCrop{MediaType: fixture.StudentImage.MediaType, SHA256: fixture.StudentImage.SHA256, ByteSize: fixture.StudentImage.ByteSize, Data: data}}
}

func imageGradingContractObject(t *testing.T, name string) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal(readImageObservationContract(t, name), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func imageGradingContractDecode(t *testing.T, value, target any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatal(err)
	}
}

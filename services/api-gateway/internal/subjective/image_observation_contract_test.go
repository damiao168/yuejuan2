package subjective

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/grading"
)

func TestImageObservationWireContract(t *testing.T) {
	var metadata struct {
		SchemaVersion string `json:"schema_version"`
		Method        string `json:"method"`
		Path          string `json:"path"`
	}
	var fixture imageAgentRequest
	var expected map[string]any
	responseJSON := readImageObservationContract(t, "fixtures/observe-response.json")
	for _, document := range []struct {
		raw  []byte
		dest any
	}{
		{readImageObservationContract(t, "contract.json"), &metadata},
		{readImageObservationContract(t, "fixtures/observe-request.json"), &fixture},
		{responseJSON, &expected},
	} {
		if err := json.Unmarshal(document.raw, document.dest); err != nil {
			t.Fatal(err)
		}
	}
	model := fixture.ManagedModel
	model.ConfigID = "model-1"
	crop := newActiveCropResolverFixture(t)
	input := grading.ScoringObservationInput{
		ScoringRunID: "scoring-run", RequestID: fixture.RequestID, InputVersionID: fixture.InputVersionID,
		SegmentID: crop.evidence.SegmentID, CropSHA256: crop.evidence.CropSHA256,
	}
	querySteps := []imageSQLStep{imageQuery("rule_snapshot->'ai_plan'", imageJSON(t, coordinatorPlan(model)))}
	for index, member := range fixture.Members {
		input.Members = append(input.Members, grading.ObservationMember{
			SegmentID: []string{"segment-1", "segment-2"}[index], QuestionID: member.QuestionID,
			QuestionNo: member.QuestionNo, QuestionType: member.QuestionType,
		})
	}
	querySteps = append(querySteps, imageQuery("SELECT iv.members_json", imageJSON(t, input.Members)))
	for _, member := range fixture.Members {
		querySteps = append(querySteps, imageQuery("rule_snapshot->'questions'", member.QuestionText))
	}
	var expectedRequest map[string]any
	if err := json.Unmarshal(readImageObservationContract(t, "fixtures/observe-request.json"), &expectedRequest); err != nil {
		t.Fatal(err)
	}

	// 用实际协调器发出请求。黄金响应来自 Python 生产入口的回归，因而可捕获任一端版本、字段或绑定漂移。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method != metadata.Method || r.URL.Path != metadata.Path || request["schema_version"] != metadata.SchemaVersion ||
			r.Header.Get("Idempotency-Key") != fixture.RequestID || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") ||
			!reflect.DeepEqual(request, expectedRequest) {
			t.Error("gateway observation request differs from the shared wire contract")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write(responseJSON); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()

	handler := coordinatorHandler(t, imageTestDB(t, querySteps...), server.URL, model).WithImageCropResolver(crop.resolver)
	projectedJSON, err := handler.ObserveStudentAnswers(t.Context(), "tenant-1", input)
	if err != nil {
		t.Fatal(err)
	}
	var projected map[string]any
	if err := json.Unmarshal(projectedJSON, &projected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(projected["student_observation"], expected["observation"]) {
		t.Fatal("gateway projection differed from the shared student observation")
	}
}

func readImageObservationContract(t *testing.T, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "grading-agent", "v3", name))
	if err != nil {
		t.Fatal(err)
	}
	return content
}

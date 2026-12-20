package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type visionTestModelStore struct {
	modelgovernance.Store
	modelgovernance.ManagedAPIConfigStore
	modelgovernance.AnswerSheetModelApplicationStore
}

func (visionTestModelStore) GetAnswerSheetModelSelection(_ context.Context, tenant string) (modelgovernance.DocumentModelSelection, error) {
	if tenant != "school-1" {
		return modelgovernance.DocumentModelSelection{}, modelgovernance.ErrAnswerSheetModelRequired
	}
	return modelgovernance.DocumentModelSelection{Mode: "model", ModelConfigID: "vision-config"}, nil
}

func (visionTestModelStore) GetManagedAPIConnection(_ context.Context, tenant, id string) (modelgovernance.ManagedAPIConnection, error) {
	return modelgovernance.ManagedAPIConnection{
		Config: modelgovernance.ManagedAPIConfig{
			ID: id, TenantID: tenant, Status: "active", CredentialConfigured: true, ModelVersion: "vision-v2",
			BaseURL: "https://model.example.test/v1", ModelName: "vision", AdapterType: "openai_compatible",
		},
		APIKey: "synthetic-provider-credential",
	}, nil
}

func TestWorkerOCRVisionRequiresScopedTaskAndPinsModel(t *testing.T) {
	const token = "synthetic-service-token-with-32-characters"
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/ocr-vision" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("unexpected authenticated agent route: %s", r.URL.Path)
		}
		var body struct {
			RequestID string `json:"request_id"`
			Operation string `json:"operation"`
			Image     string `json:"image_base64"`
			Model     struct {
				APIKey string `json:"api_key"`
			} `json:"managed_model"`
		}
		decoder := json.NewDecoder(r.Body)
		var raw map[string]json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			t.Errorf("agent did not receive a JSON object: %v", err)
		}
		data, _ := json.Marshal(raw)
		if json.Unmarshal(data, &body) != nil || body.RequestID != "task" || body.Operation != "text" ||
			body.Image != "YQ==" || body.Model.APIKey != "synthetic-provider-credential" || raw["expected_model_revision"] != nil {
			t.Error("agent must receive only the task identity, OCR input and tenant model")
		}
		_, _ = w.Write([]byte(`{"result":{"blocks":[]}}`))
	}))
	defer stub.Close()
	handler := newWorkerOCRVision(config.AIServiceConfig{URL: stub.URL, Token: token}, visionTestModelStore{})
	task := workerruntime.Task{ID: "task", TenantID: "school-1", SourceID: "source", SourceType: "ocr_task", TaskType: "ocr", QueueName: "ocr"}
	tests := []struct {
		name, tenant, queue, input string
		want                       int
	}{
		{"no lease", "", "", `{}`, http.StatusForbidden},
		{"wrong queue", "school-1", "math-verification", `{"operation":"text","image_base64":"YQ=="}`, http.StatusForbidden},
		{"unconfigured school", "school-2", "ocr", `{"operation":"text","image_base64":"YQ=="}`, http.StatusServiceUnavailable},
		{"client cannot select tenant", "school-1", "ocr", `{"operation":"text","image_base64":"YQ==","tenant":"school-2"}`, http.StatusBadRequest},
		{"client cannot select provider", "school-1", "ocr", `{"operation":"text","image_base64":"YQ==","managed_model":{}}`, http.StatusBadRequest},
		{"model changed", "school-1", "ocr", `{"operation":"text","image_base64":"YQ==","expected_model_revision":"older"}`, http.StatusConflict},
		{"current school model", "school-1", "ocr", `{"operation":"text","image_base64":"YQ=="}`, http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.input))
			if tc.tenant != "" {
				scoped := task
				scoped.TenantID, scoped.QueueName = tc.tenant, tc.queue
				req = req.WithContext(workerruntime.WithTaskCapability(req.Context(), scoped))
			}
			got := httptest.NewRecorder()
			handler.serve(got, req)
			if got.Code != tc.want {
				t.Fatalf("status = %d, want %d, body %s", got.Code, tc.want, got.Body.String())
			}
			if strings.Contains(got.Body.String(), "synthetic-provider-credential") ||
				strings.Contains(got.Body.String(), "model.example.test") {
				t.Fatal("worker response exposed provider credentials or address")
			}
			if tc.want == http.StatusOK {
				var response struct {
					Version  string          `json:"model_version"`
					Revision string          `json:"model_revision"`
					Result   json.RawMessage `json:"result"`
				}
				if err := json.Unmarshal(got.Body.Bytes(), &response); err != nil || response.Version != "vision-v2" ||
					len(response.Revision) != 64 || string(response.Result) != `{"blocks":[]}` {
					t.Fatalf("unexpected worker response: %s", got.Body.String())
				}
			}
		})
	}
}

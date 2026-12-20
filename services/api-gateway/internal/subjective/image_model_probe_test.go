package subjective

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func imageProbeHandler(url string, model *ImageModelConfig) *Handler {
	h := NewHandler(nil, NewHTTPAdapter(HTTPAdapterConfig{BaseURL: url, Token: strings.Repeat("t", 32)}), nil)
	h.WithImageModelResolver(func(_ context.Context, tenant string) (*ImageModelConfig, error) {
		if tenant != "tenant-1" {
			return nil, ErrWorkerResultVersionConflict
		}
		return model, nil
	})
	h.WithImageModelByIDResolver(func(_ context.Context, tenant, id, revision string) (*ImageModelConfig, error) {
		if tenant != "tenant-1" || id != model.ConfigID || revision != "school-selection-v1" {
			return nil, ErrWorkerResultVersionConflict
		}
		return model, nil
	})
	return h
}

func imageProbeResponse(model *ImageModelConfig, requestID string, supported bool) map[string]any {
	return map[string]any{"schema_version": ImageProtocolVersion, "request_id": requestID, "capability": map[string]any{"model_binding": imageModelBinding(model), "visual_supported": supported}}
}

func TestImageModelProbeSendsOnlySelectedInternalModelAndValidatesResponseIdentity(t *testing.T) {
	var contract struct {
		Operations map[string]struct {
			Method                string `json:"method"`
			Path                  string `json:"path"`
			RequestFixture        string `json:"request_fixture"`
			ResponseFixture       string `json:"response_fixture"`
			StatusResponseFixture string `json:"status_response_fixture"`
			IdempotencyHeader     string `json:"idempotency_header"`
		} `json:"operations"`
	}
	if err := json.Unmarshal(readImageObservationContract(t, "contract.json"), &contract); err != nil {
		t.Fatal(err)
	}
	probe := contract.Operations["probe"]
	for _, boundary := range []string{"valid", "status only", "unsupported", "schema", "request", "binding", "malformed", "oversize", "remote error"} {
		t.Run(boundary, func(t *testing.T) {
			expectedRequest := imageGradingContractObject(t, probe.RequestFixture)
			requestID := expectedRequest["request_id"].(string)
			var model ImageModelConfig
			imageGradingContractDecode(t, expectedRequest["managed_model"], &model)
			model.ConfigID = "internal-model-id"
			statusOnly := boundary == "status only"
			responseFixture := probe.ResponseFixture
			if statusOnly {
				expectedRequest["status_only"] = true
				responseFixture = probe.StatusResponseFixture
			}
			// 固定绑定来自 Python HTTP 样本。不能在测试里按 Go 的当前实现重算后再回给 Go。
			response := imageGradingContractObject(t, responseFixture)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var request map[string]any
				if json.NewDecoder(r.Body).Decode(&request) != nil || !reflect.DeepEqual(request, expectedRequest) {
					t.Error("gateway probe request differs from the shared wire contract")
				}
				if r.Method != probe.Method || r.URL.Path != probe.Path || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("t", 32) || r.Header.Get(probe.IdempotencyHeader) != requestID || r.Header.Get("Content-Type") != "application/json" {
					t.Error("probe lost authentication or request identity")
				}
				switch boundary {
				case "unsupported":
					response["capability"].(map[string]any)["visual_supported"] = false
				case "schema":
					response["schema_version"] = "another-protocol"
				case "request":
					response["request_id"] = "another-request"
				case "binding":
					response["capability"].(map[string]any)["model_binding"] = "another-model-binding"
				case "malformed":
					_, _ = w.Write([]byte("{"))
					return
				case "oversize":
					_, _ = w.Write([]byte(strings.Repeat("x", int(maxGradingAgentResponseBytes)+1)))
					return
				case "remote error":
					w.WriteHeader(http.StatusBadGateway)
					_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": ImageProtocolVersion, "request_id": requestID, "error": map[string]any{"code": "visual_model_unavailable", "retryable": true}})
					return
				}
				_ = json.NewEncoder(w).Encode(response)
			}))
			defer server.Close()
			handler := imageProbeHandler(server.URL, &model)
			if statusOnly {
				result, err := handler.ProbeExamImageModel(t.Context(), "tenant-1", *coordinatorPlan(&model).SingleModel, requestID, true)
				if err != nil || calls.Load() != 1 || result.ModelConfigID != model.ConfigID ||
					result.VisionProbeStatus != response["vision_probe_status"] || result.VisionProbeReason != response["vision_probe_reason"] ||
					result.CacheHit != response["cache_hit"] {
					t.Fatalf("gateway status did not match the wire contract: %+v err=%v", result, err)
				}
				return
			}
			raw, err := handler.ProbeImageModel(t.Context(), "tenant-1", requestID)
			if calls.Load() != 1 {
				t.Fatalf("probe did not issue exactly one request: %d", calls.Load())
			}
			if boundary == "valid" {
				var actual map[string]any
				if err != nil || json.Unmarshal(raw, &actual) != nil || !reflect.DeepEqual(actual, response) || strings.Contains(string(raw), model.APIKey) || strings.Contains(string(raw), model.BaseURL) {
					t.Fatalf("valid probe lost binding or exposed internal connection: %s err=%v", raw, err)
				}
			} else if boundary == "remote error" {
				var failure *GradingAgentError
				if !errors.As(err, &failure) || failure.Code != "visual_model_unavailable" || failure.Retryable || raw != nil {
					t.Fatalf("provider configuration failure became retryable or successful: %v", err)
				}
			} else if !errors.Is(err, ErrInvalidModelOutput) || raw != nil {
				t.Fatalf("invalid probe response was accepted: %s err=%v", raw, err)
			}
		})
	}
}

func TestExamImageModelProbePreservesStatusOnlyAndPublicStatus(t *testing.T) {
	for _, scenario := range []struct {
		name, status, reason            string
		statusOnly, supported, cacheHit bool
		wantStatus, wantReason          string
	}{
		{"active supported", "", "", false, true, false, "passed", ""},
		{"cached failed", "failed", "visual_input_rejected", true, false, true, "failed", "visual_input_rejected"},
		{"not checked", "", "", true, false, false, "not_checked", "visual_model_probe_required"},
		{"active unsupported", "", "", false, false, false, "failed", "visual_model_probe_failed"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			model := coordinatorModel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					RequestID  string `json:"request_id"`
					StatusOnly bool   `json:"status_only"`
				}
				if json.NewDecoder(r.Body).Decode(&request) != nil || request.StatusOnly != scenario.statusOnly {
					t.Error("cached status lookup changed to an active model probe")
				}
				response := imageProbeResponse(model, request.RequestID, scenario.supported)
				response["vision_probe_status"], response["vision_probe_reason"], response["cache_hit"] = scenario.status, scenario.reason, scenario.cacheHit
				_ = json.NewEncoder(w).Encode(response)
			}))
			defer server.Close()
			identity := *coordinatorPlan(model).SingleModel
			identity.BindingRevision = "school-selection-v1"
			result, err := imageProbeHandler(server.URL, model).ProbeExamImageModel(t.Context(), "tenant-1", identity, "exam-probe", scenario.statusOnly)
			if err != nil || result.ModelConfigID != model.ConfigID || result.VisionProbeStatus != scenario.wantStatus || result.VisionProbeReason != scenario.wantReason || result.CacheHit != (scenario.cacheHit && scenario.wantReason != "visual_model_probe_failed") {
				t.Fatalf("probe status mapping changed: %+v err=%v", result, err)
			}
			public := string(imageJSON(t, result))
			if strings.Contains(public, model.APIKey) || strings.Contains(public, model.BaseURL) {
				t.Fatal("public probe status included connection credentials")
			}
		})
	}
}

func TestExamImageModelProbeRejectsChangedSelectionBeforeHTTP(t *testing.T) {
	for _, boundary := range []string{"no resolver", "resolver failure", "missing model", "changed revision", "non HTTP adapter"} {
		t.Run(boundary, func(t *testing.T) {
			model := coordinatorModel()
			h := imageProbeHandler("http://no-probe.invalid", model)
			identity := *coordinatorPlan(model).SingleModel
			identity.BindingRevision = "school-selection-v1"
			wantReason := "visual_model_changed"
			switch boundary {
			case "no resolver":
				h.imageModelByIDResolver = nil
				wantReason = "visual_service_unavailable"
			case "resolver failure":
				identity.BindingRevision = "stale-school-selection"
			case "missing model":
				h.WithImageModelByIDResolver(func(context.Context, string, string, string) (*ImageModelConfig, error) { return nil, nil })
			case "changed revision":
				identity.ConfigRevision = "previous-revision"
			case "non HTTP adapter":
				h.adapter = NewMockLLMAdapter()
				wantReason = "visual_service_unavailable"
			}
			result, err := h.ProbeExamImageModel(t.Context(), "tenant-1", identity, "no-dispatch", false)
			if err != nil || result.VisionProbeStatus != "unavailable" || result.VisionProbeReason != wantReason || result.CacheHit {
				t.Fatalf("changed selection was probed: %+v err=%v", result, err)
			}
		})
	}
}

func TestImageModelProbeUnavailableAndCancelledRequestsReturnNoCapability(t *testing.T) {
	for _, boundary := range []string{"no resolver", "resolver failure", "missing credentials", "invalid URL", "cancelled transport"} {
		t.Run(boundary, func(t *testing.T) {
			model := coordinatorModel()
			h := imageProbeHandler("http://no-probe.invalid", model)
			ctx := t.Context()
			switch boundary {
			case "no resolver":
				h.imageModelResolver = nil
			case "resolver failure":
				h.WithImageModelResolver(func(context.Context, string) (*ImageModelConfig, error) {
					return nil, errors.New("selection unavailable")
				})
			case "missing credentials":
				model.APIKey = ""
			case "invalid URL":
				h.adapter.(*HTTPAdapter).baseURL = "://invalid"
			case "cancelled transport":
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelled
			}
			raw, err := h.ProbeImageModel(ctx, "tenant-1", "unavailable-probe")
			if raw != nil || err == nil {
				t.Fatalf("unavailable probe returned a capability: %s err=%v", raw, err)
			}
			if boundary == "cancelled transport" {
				var failure *GradingAgentError
				if !errors.As(err, &failure) || failure.Code != "visual_model_probe_unavailable" || !errors.Is(err, context.Canceled) {
					t.Fatalf("transport cancellation lost its cause: %v", err)
				}
			}
		})
	}
}

package subjective

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPAdapterV2SendsSanitizedEvidenceAndReturnsOnlyCandidates(t *testing.T) {
	metadata := loadGradingAgentV2JSON(t, "contract.json")
	route, ok := metadata["http_route"].(map[string]any)
	if !ok || metadata["http_route_enabled"] != true {
		t.Fatal("v2 HTTP route must be declared in the contract")
	}
	idempotencyHeader, ok := route["idempotency_header"].(string)
	if !ok {
		t.Fatal("v2 idempotency header must be declared in the contract")
	}
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != route["method"] || r.URL.Path != route["path"] {
			t.Errorf("unexpected route: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+adapterTestToken || r.Header.Get(idempotencyHeader) != "sg-test-request-0001" {
			t.Error("missing governed request headers")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatal(err)
		}
		writeMathAgentV2Success(t, w, nil)
	}))
	defer server.Close()

	input := validMathV2AdapterInput()
	input.ActiveCrop = ptrResolvedActiveCrop(validResolvedActiveCrop(t))
	output, err := testHTTPAdapterV2(server.URL).Grade(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(received)
	if !strings.Contains(string(body), `"math_evidence"`) || strings.Contains(string(body), `"ast"`) || strings.Contains(string(body), `"details"`) {
		t.Fatalf("v2 request did not preserve the sanitized math boundary: %s", body)
	}
	if _, exists := received["suggested_score"]; exists {
		t.Fatal("request exposed a model-owned suggested score")
	}
	if output.SuggestedScore != 0 || output.MathScore != nil || len(output.MathCandidates) != 1 || output.MathCandidates[0].RubricPointID != "p1" {
		t.Fatalf("model response escaped candidate-only mapping: %#v", output)
	}
	if output.Telemetry.Usage.InputTokens != 211 || output.Telemetry.Usage.OutputTokens != 34 || output.Telemetry.Usage.TotalTokens != 245 {
		t.Fatalf("v2 provider usage was not mapped: %#v", output.Telemetry.Usage)
	}
}

func TestHTTPAdapterV2ChecksConfiguredNativeProviderIdentity(t *testing.T) {
	for _, responseAdapter := range []string{"dashscope_native", "openai_compatible"} {
		t.Run(responseAdapter, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeMathAgentV2Success(t, w, map[string]any{"telemetry": map[string]any{
					"adapter": responseAdapter, "provider": "aliyun", "deployment": "synthetic-dashscope-test",
					"region": "cn", "attempts": 1, "repair_attempted": false, "prior_error_codes": []string{}, "elapsed_ms": 1,
				}})
			}))
			defer server.Close()
			adapter := testHTTPAdapterV2(server.URL)
			adapter.base.adapterType = "dashscope_native"
			adapter.base.providerKey = "aliyun"
			adapter.base.deploymentKey = "synthetic-dashscope-test"
			adapter.base.deploymentRegion = "cn"
			input := validMathV2AdapterInput()
			input.ActiveCrop = ptrResolvedActiveCrop(validResolvedActiveCrop(t))

			// 供应商切换由部署配置生效，候选映射必须带回相同的适配器身份。
			output, err := adapter.Grade(context.Background(), input)
			if responseAdapter == adapter.base.adapterType {
				if err != nil || output.Telemetry.Adapter != responseAdapter {
					t.Fatalf("configured provider response was rejected: %v", err)
				}
				return
			}
			var failure *GradingAgentError
			if !errors.As(err, &failure) || failure.Code != "agent_telemetry_invalid" {
				t.Fatalf("mismatched provider identity was accepted: %v", err)
			}
		})
	}
}

func TestHTTPAdapterV2RejectsScoreInjectionAndInconsistentAlternativeRisk(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra map[string]any
	}{
		{name: "score injection", extra: map[string]any{"suggested_score": 999}},
		{name: "alternative risk missing", extra: map[string]any{"alternative_solution_candidate": true}},
		{name: "missing candidate array", extra: map[string]any{"criterion_candidates": nil}},
		{name: "missing alternative assertion", extra: map[string]any{"alternative_solution_candidate": nil}},
		{name: "null mock assertion", extra: map[string]any{"mock": json.RawMessage("null")}},
		{name: "duplicate risk", extra: map[string]any{"risk_flags": []string{"human_review_required", "human_review_required"}}},
		{name: "missing confidence", extra: map[string]any{"criterion_candidates": []any{map[string]any{"rubric_point_id": "p1", "status": "uncertain", "evidence_ids": []string{}, "reason_code": "unsure"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeMathAgentV2Success(t, w, tc.extra)
			}))
			defer server.Close()
			input := validMathV2AdapterInput()
			input.ActiveCrop = ptrResolvedActiveCrop(validResolvedActiveCrop(t))
			_, err := testHTTPAdapterV2(server.URL).Grade(context.Background(), input)
			if err == nil {
				t.Fatal("unsafe v2 response was accepted")
			}
		})
	}
}

func writeMathAgentV2Success(t *testing.T, w http.ResponseWriter, extra map[string]any) {
	t.Helper()
	payload := map[string]any{
		"schema_version": "grading-agent-v2", "request_id": "sg-test-request-0001", "status": "candidate_mapping", "delivery": "teacher_suggestion",
		"criterion_candidates":           []any{map[string]any{"rubric_point_id": "p1", "status": "supported", "evidence_ids": []string{"s1", "f1"}, "confidence": .91, "reason_code": "semantic_alignment"}},
		"alternative_solution_candidate": false, "risk_flags": []string{"human_review_required"}, "needs_human_review": true,
		"model_version": "Qwen/Qwen3-4B-GGUF:Q4_K_M", "prompt_version": "subjective-governed-cn-subject-routing-v6", "rubric_version": "rubric-v3",
		"capability_profile": "local-pilot-v1", "mock": false,
		"telemetry": map[string]any{"adapter": "openai_compatible", "provider": "openai_compatible", "deployment": "api-default", "region": "external", "attempts": 1, "repair_attempted": false, "prior_error_codes": []string{}, "elapsed_ms": 1, "usage": map[string]any{"input_tokens": 211, "cached_input_tokens": 100, "output_tokens": 34, "reasoning_tokens": 5, "total_tokens": 245}},
	}
	for key, value := range extra {
		if value == nil {
			delete(payload, key)
			continue
		}
		payload[key] = value
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		t.Fatal(err)
	}
}

func ptrResolvedActiveCrop(value ResolvedActiveCrop) *ResolvedActiveCrop { return &value }

func testHTTPAdapterV2(baseURL string) *HTTPAdapterV2 {
	return &HTTPAdapterV2{base: testHTTPAdapter(baseURL, 0)}
}

package server

import (
	"bytes"
	"context"
	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/deps"
	"edugrade-enterprise/services/api-gateway/internal/exam"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/observability"
	"edugrade-enterprise/services/api-gateway/internal/org"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func testConfig() config.Config {
	return config.Config{
		Service: config.ServiceConfig{
			Name:             "api-gateway-test",
			Environment:      "test",
			Host:             "127.0.0.1",
			Port:             0,
			LogLevel:         "error",
			ReadinessTimeout: 100 * time.Millisecond,
			ShutdownTimeout:  time.Second,
		},
		Auth: config.AuthConfig{SessionTTL: time.Hour},
		ModelSecrets: config.ModelSecretConfig{
			MasterKey:         "memory-e2e-model-credential-master-key",
			ReviewEvidenceKey: "memory-e2e-independent-review-evidence-key",
		},
		Security: config.SecurityConfig{
			MaxHeaderBytes:      1 << 20,
			MaxRequestBodyBytes: 2 * 1024 * 1024,
			CORSAllowedOrigins:  []string{"http://127.0.0.1:5174"},
			CORSAllowedMethods:  []string{"GET", "POST", "OPTIONS"},
			CORSAllowedHeaders:  []string{"Authorization", "Content-Type", "X-Request-ID", "X-Trace-ID"},
		},
		Observability: config.ObservabilityConfig{
			SlowRequestThreshold: time.Second,
		},
		AIService: config.AIServiceConfig{
			ModelVersion:      "Qwen/Qwen3-4B-GGUF:Q4_K_M",
			ProviderKey:       "local",
			DeploymentKey:     "local-qwen3-4b-q4-k-m",
			AdapterType:       "local_llama_cpp",
			DeploymentRegion:  "on_premise",
			CapabilityProfile: "local-pilot-v1",
		},
	}
}

func testAuthStore(t *testing.T) *auth.MemoryStore {
	t.Helper()
	return testAuthStoreWithPermissions(t, []string{"system:read", "org:manage", "student:import", "exam:manage"})
}

func testAuthStoreWithPermissions(t *testing.T, permissions []string) *auth.MemoryStore {
	t.Helper()
	hash, err := auth.HashPassword("secret123")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	store := auth.NewMemoryStore()
	store.AddUser(auth.UserWithPassword{
		User: auth.User{
			ID:          "user-1",
			TenantID:    "tenant-1",
			TenantCode:  "demo",
			Username:    "teacher",
			DisplayName: "Teacher",
			Status:      "active",
			Roles:       []string{"teacher"},
			Permissions: permissions,
			DataScope:   map[string]any{"scope": "school", "synthetic": true},
		},
		PasswordHash: hash,
	})
	return store
}

func TestHealth(t *testing.T) {
	router := NewRouter(testConfig(), logger.New(io.Discard, "error"), nil, testAuthStore(t), org.NewMemoryStore(), exam.NewMemoryStore(), paper.NewMemoryStore())
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
	if rec.Header().Get("X-Request-ID") == "" {
		t.Fatal("missing X-Request-ID header")
	}
	if rec.Header().Get("X-Trace-ID") == "" {
		t.Fatal("missing X-Trace-ID header")
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing security headers: %#v", rec.Header())
	}
}

func TestModelGovernanceRoutesEnforceSeparateReadAndManagePermissions(t *testing.T) {
	authStore := testAuthStoreWithPermissions(t, []string{"model:read", "model:policy:manage"})
	router := NewRouter(
		testConfig(),
		logger.New(io.Discard, "error"),
		nil,
		authStore,
		org.NewMemoryStore(),
		exam.NewMemoryStore(),
		paper.NewMemoryStore(),
	)
	token := serverLogin(t, router)

	listRequest := httptest.NewRequest(http.MethodGet, "/api/v1/model-providers", nil)
	listRequest.Header.Set("Authorization", "Bearer "+token)
	listResponse := httptest.NewRecorder()
	router.ServeHTTP(listResponse, listRequest)
	if listResponse.Code != http.StatusOK ||
		!strings.Contains(listResponse.Body.String(), `"providers":[]`) ||
		strings.Contains(listResponse.Body.String(), `"credential_ref":`) {
		t.Fatalf("governed provider read returned %d: %s", listResponse.Code, listResponse.Body.String())
	}

	approvalListRequest := httptest.NewRequest(http.MethodGet, "/api/v1/model-sandbox-approvals", nil)
	approvalListRequest.Header.Set("Authorization", "Bearer "+token)
	approvalListResponse := httptest.NewRecorder()
	router.ServeHTTP(approvalListResponse, approvalListRequest)
	if approvalListResponse.Code != http.StatusOK {
		t.Fatalf("model read permission did not allow sandbox approval history: %d %s",
			approvalListResponse.Code, approvalListResponse.Body.String())
	}

	evaluationListRequest := httptest.NewRequest(http.MethodGet, "/api/v1/model-evaluation-runs", nil)
	evaluationListRequest.Header.Set("Authorization", "Bearer "+token)
	evaluationListResponse := httptest.NewRecorder()
	router.ServeHTTP(evaluationListResponse, evaluationListRequest)
	if evaluationListResponse.Code != http.StatusOK {
		t.Fatalf("model read permission did not allow evaluation history: %d %s",
			evaluationListResponse.Code, evaluationListResponse.Body.String())
	}

	createRequest := httptest.NewRequest(http.MethodPost, "/api/v1/model-providers", strings.NewReader(`{}`))
	createRequest.Header.Set("Authorization", "Bearer "+token)
	createRequest.Header.Set("Content-Type", "application/json")
	createResponse := httptest.NewRecorder()
	router.ServeHTTP(createResponse, createRequest)
	if createResponse.Code != http.StatusForbidden {
		t.Fatalf("model read permission unexpectedly allowed provider management: %d %s", createResponse.Code, createResponse.Body.String())
	}

	approvalCreateRequest := httptest.NewRequest(http.MethodPost, "/api/v1/model-sandbox-approvals", strings.NewReader(`{}`))
	approvalCreateRequest.Header.Set("Authorization", "Bearer "+token)
	approvalCreateRequest.Header.Set("Content-Type", "application/json")
	approvalCreateResponse := httptest.NewRecorder()
	router.ServeHTTP(approvalCreateResponse, approvalCreateRequest)
	if approvalCreateResponse.Code != http.StatusForbidden {
		t.Fatalf("model read permission unexpectedly allowed sandbox approval management: %d %s",
			approvalCreateResponse.Code, approvalCreateResponse.Body.String())
	}

	evaluationCreateRequest := httptest.NewRequest(http.MethodPost, "/api/v1/model-evaluation-runs", strings.NewReader(`{}`))
	evaluationCreateRequest.Header.Set("Authorization", "Bearer "+token)
	evaluationCreateRequest.Header.Set("Content-Type", "application/json")
	evaluationCreateResponse := httptest.NewRecorder()
	router.ServeHTTP(evaluationCreateResponse, evaluationCreateRequest)
	if evaluationCreateResponse.Code != http.StatusForbidden {
		t.Fatalf("policy management permission unexpectedly allowed model evaluation management: %d %s",
			evaluationCreateResponse.Code, evaluationCreateResponse.Body.String())
	}

	policyRequest := httptest.NewRequest(http.MethodPut, "/api/v1/model-policy", strings.NewReader(`{
	  "display_name":"Default local-only policy",
	  "mode":"local_only",
	  "external_enabled":false,
	  "text_export_enabled":false,
	  "image_export_enabled":false,
	  "allowed_deployments":[],
	  "max_cost_micros_per_question":0,
	  "max_cost_micros_per_exam":0,
	  "fallback_mode":"manual_only",
	  "expected_version":1,
	  "reason":"confirm tenant local-only policy"
	}`))
	policyRequest.Header.Set("Authorization", "Bearer "+token)
	policyRequest.Header.Set("Content-Type", "application/json")
	policyResponse := httptest.NewRecorder()
	router.ServeHTTP(policyResponse, policyRequest)
	if policyResponse.Code != http.StatusOK || !strings.Contains(policyResponse.Body.String(), `"version":2`) {
		t.Fatalf("model policy permission returned %d: %s", policyResponse.Code, policyResponse.Body.String())
	}
}

func TestModelEvaluationManagePermissionAllowsMutationRoute(t *testing.T) {
	authStore := testAuthStoreWithPermissions(t, []string{"model:evaluation:manage"})
	router := NewRouter(
		testConfig(),
		logger.New(io.Discard, "error"),
		nil,
		authStore,
		org.NewMemoryStore(),
		exam.NewMemoryStore(),
		paper.NewMemoryStore(),
	)
	token := serverLogin(t, router)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/model-evaluation-runs", strings.NewReader(`{}`))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("evaluation management permission did not reach strict request validation: %d %s",
			response.Code, response.Body.String())
	}
}

func TestRequestTraceHeadersAndAccessLog(t *testing.T) {
	var logs bytes.Buffer
	router := NewRouter(testConfig(), logger.New(&logs, "info"), nil, testAuthStore(t), org.NewMemoryStore(), exam.NewMemoryStore(), paper.NewMemoryStore())
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("X-Request-ID", "018f47ad-9d77-7c71-b1f6-7d5d171ac342")
	req.Header.Set("X-Trace-ID", "4bf92f3577b34da6a3ce929d0e0e4736")
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if got := rec.Header().Get("X-Request-ID"); got != "018f47ad-9d77-7c71-b1f6-7d5d171ac342" {
		t.Fatalf("expected propagated request id, got %q", got)
	}
	if got := rec.Header().Get("X-Trace-ID"); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("expected propagated trace id, got %q", got)
	}
	var payload map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logs.Bytes()), &payload); err != nil {
		t.Fatalf("decode access log: %v; raw=%s", err, logs.String())
	}
	if payload["request_id"] != "018f47ad-9d77-7c71-b1f6-7d5d171ac342" || payload["trace_id"] != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("access log missing correlation ids: %#v", payload)
	}
	if payload["event"] != "api_request" || payload["log_stream"] != "system" {
		t.Fatalf("access log must identify system API request event: %#v", payload)
	}
}

func TestSystemInfo(t *testing.T) {
	router := NewRouter(testConfig(), logger.New(io.Discard, "error"), nil, testAuthStore(t), org.NewMemoryStore(), exam.NewMemoryStore(), paper.NewMemoryStore())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/info", nil)
	req.Header.Set("Authorization", "Bearer "+serverLogin(t, router))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}
	var body struct {
		Capabilities   []string `json:"capabilities"`
		NotImplemented []string `json:"not_implemented"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode system info: %v", err)
	}
	for _, capability := range []string{"exam_management", "paper_metadata", "question_config", "rubric_versioning", "paper_config_validation", "file_upload", "object_storage", "private_file_download", "submission_collection", "submission_pages", "submission_quality_gate", "ocr_task_management", "ocr_result_ingestion", "answer_segmentation_metadata", "answer_segment_manual_review", "agent_orchestration_control_plane", "agent_task_management", "agent_task_retry", "agent_human_review_trigger", "answer_segment_answer_capture", "rule_based_objective_grading", "ai_grade_recording", "grading_low_confidence_review_trigger", "subjective_ai_grading_interface", "mock_llm_grading_adapter", "subjective_ai_grade_failure_recording", "model_governance_api", "model_secret_reference_probe", "offline_model_evaluation", "rule_based_evidence_verification", "evidence_agent_job_recording", "evidence_failure_review_trigger", "human_review_task_management", "human_grade_recording", "review_assignment_workflow", "double_mark_policy_config", "double_mark_review_sessions", "arbitration_task_management", "final_grade_recording", "submission_grade_aggregation", "grade_confirmation_workflow", "grade_publish_quality_gate", "published_student_grade_lookup", "grade_csv_export_with_watermark", "student_appeal_submission", "appeal_review_workflow", "score_adjustment_audit_trail", "appeal_statistics", "student_learning_report", "exam_report_overview", "class_learning_report", "question_item_analysis", "grading_quality_report", "report_csv_export"} {
		if !slices.Contains(body.Capabilities, capability) {
			t.Fatalf("system info must disclose %s capability: %s", capability, rec.Body)
		}
	}
	if !slices.Contains(body.NotImplemented, "real_subjective_model_inference") {
		t.Fatalf("system info must disclose real_subjective_model_inference as unimplemented in mock mode: %s", rec.Body)
	}
	for _, capability := range []string{"ocr_engine_inference", "agent_worker_runtime"} {
		if !slices.Contains(body.Capabilities, capability) || slices.Contains(body.NotImplemented, capability) {
			t.Fatalf("system info must disclose %s only as implemented: %s", capability, rec.Body)
		}
	}
}

func TestReadyHealthy(t *testing.T) {
	router := NewRouter(testConfig(), logger.New(io.Discard, "error"), []deps.Checker{
		deps.StaticChecker{CheckerName: "postgres"},
		deps.StaticChecker{CheckerName: "redis"},
	}, testAuthStore(t), org.NewMemoryStore(), exam.NewMemoryStore(), paper.NewMemoryStore())
	req := httptest.NewRequest(http.MethodGet, "/ready", nil)
	req.Header.Set("Authorization", "Bearer "+serverLogin(t, router))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"status":"ready"`) {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

func TestReadyUnhealthy(t *testing.T) {
	router := NewRouter(testConfig(), logger.New(io.Discard, "error"), []deps.Checker{
		deps.StaticChecker{CheckerName: "postgres", Err: errors.New("down")},
	}, testAuthStore(t), org.NewMemoryStore(), exam.NewMemoryStore(), paper.NewMemoryStore())
	req := httptest.NewRequest(http.MethodGet, "/ready", nil)
	req.Header.Set("Authorization", "Bearer "+serverLogin(t, router))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status 503, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"status":"not_ready"`) {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

func TestReadyRequiredProbeHonorsRequestDeadline(t *testing.T) {
	// 依赖收到取消后还要等底层 I/O 退出。就绪接口必须先拒绝流量，不能等它迟到的成功结果。
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})
	checker := deps.NewAuthRateLimiterChecker(nil).WithProbe(func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		select {
		case <-release:
		case <-time.After(2 * time.Second):
		}
		return nil
	})
	cfg := testConfig()
	cfg.Service.ReadinessTimeout = 20 * time.Second
	router := NewRouter(cfg, logger.New(io.Discard, "error"), []deps.Checker{checker},
		testAuthStore(t), org.NewMemoryStore(), exam.NewMemoryStore(), paper.NewMemoryStore())
	token := serverLogin(t, router)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/ready", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	start := time.Now()
	router.ServeHTTP(rec, req)
	elapsed := time.Since(start)
	t.Logf("GET /ready request_deadline=100ms elapsed=%v HTTP=%d body=%s", elapsed, rec.Code, rec.Body)
	select {
	case <-started:
	default:
		t.Fatal("required probe was never started")
	}
	if elapsed >= time.Second || !errors.Is(ctx.Err(), context.DeadlineExceeded) ||
		rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"status":"not_ready"`) ||
		!strings.Contains(rec.Body.String(), `{"name":"auth_rate_limiter","status":"error","required":true}`) {
		t.Fatal("late required probe did not fail readiness at the request deadline")
	}
}

func TestReadyRequiredProbePanicIsReported(t *testing.T) {
	cfg := testConfig()
	registry := observability.NewRegistry()
	checker := deps.NewAuthRateLimiterChecker(nil).WithProbe(func(context.Context) error {
		panic("synthetic-private-input")
	})
	router := NewRouterComplete(RouterDependencies{
		Config: cfg, Logger: logger.New(io.Discard, "error"), Metrics: registry, Checkers: []deps.Checker{checker},
		Modules: NewApplicationModules(ApplicationDependencies{
			Config: cfg, ObjectStore: files.NewMemoryObjectStorage(),
		}, NewMemoryApplicationStores()),
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"status":"not_ready"`) ||
		strings.Contains(rec.Body.String(), "synthetic-private-input") {
		t.Fatalf("unexpected readiness after probe panic: HTTP %d body=%s", rec.Code, rec.Body)
	}
	metrics := httptest.NewRecorder()
	registry.ServeHTTP(metrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(metrics.Body.String(), `edugrade_goroutine_panics_total{worker="readiness_probe"} 1`) {
		t.Fatal("missing readiness probe panic counter")
	}
}

func TestReadyReportsOptionalHTTPProbeTimeout(t *testing.T) {
	// 两个上游各自接受连接但不发响应头。后置的必需依赖应保留已完成的健康结果。
	requests := make(chan string, 2)
	stopped := make(chan struct{}, 2)
	blackHole := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		requests <- r.URL.Path
		select {
		case <-r.Context().Done():
			stopped <- struct{}{}
		case <-t.Context().Done():
		}
	})
	qdrant, ai := httptest.NewServer(blackHole), httptest.NewServer(blackHole)
	t.Cleanup(qdrant.Close)
	t.Cleanup(ai.Close)
	cfg := testConfig()
	cfg.Service.ReadinessTimeout = 20 * time.Second
	router := NewRouter(cfg, logger.New(io.Discard, "error"), []deps.Checker{
		deps.NewQdrantChecker(config.QdrantConfig{URL: qdrant.URL}),
		deps.NewAIServiceChecker(config.AIServiceConfig{Enabled: true, URL: ai.URL}, cfg.Service.Environment),
		deps.StaticChecker{CheckerName: "postgres"},
	}, testAuthStore(t), org.NewMemoryStore(), exam.NewMemoryStore(), paper.NewMemoryStore())
	gateway := httptest.NewServer(router)
	t.Cleanup(gateway.Close)

	// 从外部客户端发起请求计到完整读取响应体，超时保护与验收上限相同。
	const limit = 5 * time.Second
	client := gateway.Client()
	client.Timeout = limit
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, gateway.URL+"/ready", nil)
	if err != nil {
		t.Fatal(err)
	}
	// 旧版 /ready 需要 system:read。提前登录，计时仍包含网关校验当前会话的开销。
	req.Header.Set("Authorization", "Bearer "+serverLogin(t, router))
	started := time.Now()
	response, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /ready failed after %v: %v", time.Since(started), err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	elapsed := time.Since(started)
	t.Logf("GET /ready black_holes=2 elapsed=%v limit=%v HTTP=%d body=%s", elapsed, limit, response.StatusCode, body)
	if err != nil || elapsed >= limit {
		t.Fatalf("readiness must return a complete response within %v: elapsed=%v error=%v", limit, elapsed, err)
	}
	if response.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"status":"ready"`)) ||
		!bytes.Contains(body, []byte(`{"name":"qdrant","status":"error","required":false}`)) ||
		!bytes.Contains(body, []byte(`{"name":"ai_service","status":"error","required":false}`)) ||
		!bytes.Contains(body, []byte(`{"name":"postgres","status":"ok","required":true}`)) {
		t.Fatalf("unexpected readiness: HTTP %d body=%s", response.StatusCode, body)
	}
	if len(requests) != 2 {
		t.Fatalf("only %d probes reached an upstream", len(requests))
	}
	paths := []string{<-requests, <-requests}
	slices.Sort(paths)
	if !slices.Equal(paths, []string{"/healthz", "/ready"}) {
		t.Fatalf("unexpected upstream probe paths: %v", paths)
	}
	for range 2 {
		select {
		case <-stopped:
		case <-time.After(time.Second):
			t.Fatal("an upstream request outlived the readiness timeout")
		}
	}
}

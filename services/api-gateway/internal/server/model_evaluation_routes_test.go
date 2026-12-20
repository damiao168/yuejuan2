package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
)

func TestModelEvaluationHTTPContract(t *testing.T) {
	const base = "/api/v1/model-evaluation-runs"
	const school = "00000000-0000-0000-0000-000000000020"
	const otherSchool = "00000000-0000-0000-0000-000000000030"
	const reason = "人工核对离线证据"
	const password = "Synthetic evaluation password 2026!"
	stores := NewMemoryApplicationStores()
	router := NewRouterWithApplicationStores(testConfig(), logger.New(io.Discard, "error"), nil, files.NewMemoryObjectStorage(), stores)
	request := func(roleToken, method, path string, body, output any, wantStatus int) string {
		t.Helper()
		var data []byte
		if body != nil {
			var err error
			data, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(data))
		if roleToken != "" {
			req.Header.Set("Authorization", "Bearer "+roleToken)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != wantStatus {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, rec.Code, wantStatus, rec.Body)
		}
		if output != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), output); err != nil {
				t.Fatalf("%s %s response: %v", method, path, err)
			}
		}
		return rec.Body.String()
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	login := func(user auth.User) string {
		t.Helper()
		user.Status = "active"
		stores.Identity.Auth.(*auth.MemoryStore).AddUser(auth.UserWithPassword{User: user, PasswordHash: hash})
		var session struct {
			AccessToken string `json:"access_token"`
		}
		request("", http.MethodPost, "/api/v1/auth/token",
			map[string]string{"tenant_code": user.TenantCode, "username": user.Username, "password": password}, &session, http.StatusOK)
		return session.AccessToken
	}
	manager := login(auth.User{
		ID: "00000000-0000-0000-0000-000000000010", TenantID: auth.PlatformTenantID,
		TenantCode: "platform", Username: "evaluation_manager", Roles: []string{"platform_admin"},
		Permissions: []string{"model:read", "model:evaluation:manage"}, DataScope: map[string]any{"scope": "platform"},
	})
	reader := login(auth.User{
		ID: "00000000-0000-0000-0000-000000000011", TenantID: school,
		TenantCode: "school-a", Username: "evaluation_reader", Roles: []string{"teacher"},
		Permissions: []string{"model:read"}, DataScope: map[string]any{"scope": "exam_task"},
	})

	verified := modelgovernance.ManagedAPICheckResult{OK: true}
	probe := modelgovernance.ManagedAPIProbeResult{
		OK: true, ProbeMode: "capability", GeneratedRequest: true,
		CredentialCheck: verified, ModelCheck: verified, CapabilityCheck: verified,
	}
	models := stores.AIGovernance.ModelGovernance.(*modelgovernance.MemoryStore)
	addModel := func(tenant, name string) string {
		t.Helper()
		item, err := models.CreateManagedAPIConfig(t.Context(), tenant, "", modelgovernance.ManagedAPIConfigInput{
			ProviderKey: "custom", DisplayName: name, AdapterType: "openai_compatible", BaseURL: "https://evaluation.example.test/v1",
			APIKey: "synthetic-evaluation-key-2026", ModelName: name, ModelVersion: "v1",
			Region: "global", Status: "active", InitialProbe: &probe,
		})
		if err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	first, second, outside := addModel(school, "model-a"), addModel(school, "model-b"), addModel(otherSchool, "outside-model")
	scope := "?tenant_id=" + school
	policyPath := "/api/v1/model-policy" + scope
	beforePolicy := request(manager, http.MethodGet, policyPath, nil, nil, http.StatusOK)

	create := modelgovernance.EvaluationRunInput{
		TenantID: school, Key: "math-evaluation", DisplayName: "数学评测",
		DatasetReference: "math-frozen-report", DatasetSHA256: strings.Repeat("a", 64),
		AuthorizationRef: "approval-1", EvidenceClass: modelgovernance.EvaluationEvidenceAuthorizedFrozenSet,
		Subject: "数学", Grade: "九年级", QuestionType: "short_answer", Modality: "text", SampleCount: 4, RepeatCount: 2, Reason: reason,
	}
	var runResponse struct {
		Run modelgovernance.EvaluationRun `json:"evaluation_run"`
	}
	request(manager, http.MethodPost, base, create, &runResponse, http.StatusCreated)
	run := runResponse.Run
	if run.ID == "" || run.TenantID != school || run.Status != "draft" || run.EvidenceClass != "authorized_frozen_set" {
		t.Fatalf("invalid new evaluation run: %+v", run)
	}
	otherCreate := create
	otherCreate.TenantID = otherSchool
	request(manager, http.MethodPost, base, otherCreate, nil, http.StatusCreated)

	path := base + "/" + run.ID
	candidate := modelgovernance.EvaluationCandidateInput{
		ModelConfigID: first, PromptVersion: "prompt-1", RubricVersion: "rubric-1",
		EvaluatedSamples: 4, TeacherReviewedSamples: 4, TeacherAcceptedSamples: 3, SeriousErrorSamples: 1,
		EvidenceValidSamples: 2, RepeatComparisons: 4, StableRepeatSamples: 3,
		P95LatencyMS: 120, TotalCostMicros: 100, Reason: reason,
	}
	transition := modelgovernance.EvaluationTransitionInput{Reason: reason}
	request("", http.MethodGet, base+scope, nil, nil, http.StatusUnauthorized)
	request(reader, http.MethodGet, base+scope, nil, nil, http.StatusOK)
	request(reader, http.MethodGet, base+"?tenant_id="+otherSchool, nil, nil, http.StatusForbidden)
	request(reader, http.MethodPost, base, create, nil, http.StatusForbidden)
	request(reader, http.MethodPost, path+"/candidates"+scope, candidate, nil, http.StatusForbidden)
	request(reader, http.MethodPost, path+"/complete"+scope, transition, nil, http.StatusForbidden)
	request(reader, http.MethodPost, path+"/invalidate"+scope, transition, nil, http.StatusForbidden)

	// 平台权限可以选择学校，候选模型和批次仍须同校。
	candidate.ModelConfigID = outside
	request(manager, http.MethodPost, path+"/candidates"+scope, candidate, nil, http.StatusNotFound)
	request(manager, http.MethodPost, path+"/candidates?tenant_id="+otherSchool, candidate, nil, http.StatusNotFound)
	candidate.ModelConfigID = first
	var candidateResponse struct {
		Candidate struct {
			RunID         string             `json:"run_id"`
			ModelConfigID string             `json:"model_config_id"`
			P95LatencyMS  int64              `json:"p95_latency_ms"`
			Metrics       map[string]float64 `json:"metrics"`
		} `json:"candidate"`
	}
	request(manager, http.MethodPost, path+"/candidates"+scope, candidate, &candidateResponse, http.StatusCreated)
	got := candidateResponse.Candidate
	if got.RunID != run.ID || got.ModelConfigID != first || got.P95LatencyMS != 120 {
		t.Fatalf("candidate identity or latency missing: %+v", got)
	}
	for key, want := range map[string]float64{
		"teacher_acceptance_rate": .75, "serious_error_rate": .25, "evidence_validity_rate": .5,
		"stability_rate": .75, "average_cost_micros": 25,
	} {
		if got.Metrics[key] != want {
			t.Errorf("candidate %s = %v, want %v", key, got.Metrics[key], want)
		}
	}
	request(manager, http.MethodPost, path+"/complete"+scope, transition, nil, http.StatusBadRequest)
	candidate.ModelConfigID = second
	request(manager, http.MethodPost, path+"/candidates"+scope, candidate, nil, http.StatusCreated)
	runResponse.Run = modelgovernance.EvaluationRun{}
	request(manager, http.MethodPost, path+"/complete"+scope, transition, &runResponse, http.StatusOK)
	if runResponse.Run.Status != "completed" || runResponse.Run.CompletedAt == nil || len(runResponse.Run.Candidates) != 2 {
		t.Fatalf("invalid completed evaluation run: %+v", runResponse.Run)
	}
	request(manager, http.MethodPost, path+"/candidates"+scope, candidate, nil, http.StatusConflict)
	// 冻结只改变评测批次。用公开读取接口核对审批记录和评分策略没有被一并修改。
	if gotPolicy := request(manager, http.MethodGet, policyPath, nil, nil, http.StatusOK); gotPolicy != beforePolicy {
		t.Fatalf("freezing evaluation changed the scoring policy: %s", gotPolicy)
	}
	var approvalResponse struct {
		Approvals []modelgovernance.ModelApproval `json:"model_approvals"`
	}
	request(manager, http.MethodGet, "/api/v1/model-approvals"+scope, nil, &approvalResponse, http.StatusOK)
	if approvalResponse.Approvals == nil || len(approvalResponse.Approvals) != 0 {
		t.Fatalf("freezing evaluation created model approvals or lost the approval list: %+v", approvalResponse)
	}

	runResponse.Run = modelgovernance.EvaluationRun{}
	request(manager, http.MethodPost, path+"/invalidate"+scope, transition, &runResponse, http.StatusOK)
	if runResponse.Run.Status != "invalidated" || runResponse.Run.InvalidatedAt == nil {
		t.Fatalf("invalid invalidated evaluation run: %+v", runResponse.Run)
	}
	var listResponse struct {
		Runs []modelgovernance.EvaluationRun `json:"evaluation_runs"`
	}
	request(reader, http.MethodGet, base+scope, nil, &listResponse, http.StatusOK)
	if len(listResponse.Runs) != 1 || listResponse.Runs[0].ID != run.ID || listResponse.Runs[0].Status != "invalidated" {
		t.Fatalf("school evaluation history missing invalidated run: %+v", listResponse.Runs)
	}
}

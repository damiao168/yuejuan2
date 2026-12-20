package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/assessment"
	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/subjective"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type batchReplayBoundaries struct {
	*auth.MemoryStore
	lookups int
}

func (s *batchReplayBoundaries) ResolveResourceBoundary(ctx context.Context, scope auth.AccessScope, kind, id string) (auth.ResourceBoundary, error) {
	s.lookups++
	return s.MemoryStore.ResolveResourceBoundary(ctx, scope, kind, id)
}

type batchReplayTrials struct {
	*subjective.MemoryStore
	authorizations int
}

func (s *batchReplayTrials) AuthorizeTrialBatch(ctx context.Context, tenantID, batchID string, policy subjective.ModelPolicy) error {
	s.authorizations++
	return s.MemoryStore.AuthorizeTrialBatch(ctx, tenantID, batchID, policy)
}

type batchReplayReceipts struct {
	*idempotency.MemoryStore
	begins int
}

func (s *batchReplayReceipts) Begin(ctx context.Context, input idempotency.BeginInput) (idempotency.Record, bool, error) {
	s.begins++
	return s.MemoryStore.Begin(ctx, input)
}

func TestSubjectiveBatchEnqueueReplayChecksCurrentTrialOnProductionRoute(t *testing.T) {
	for _, terminal := range []string{"stopped", "invalidated"} {
		t.Run(terminal, func(t *testing.T) {
			const tenantID, actorID, session = "tenant-a", "trial-manager", "batch-replay-session"
			stores := NewMemoryApplicationStores()
			identities := &batchReplayBoundaries{MemoryStore: auth.NewMemoryStore()}
			trials := &batchReplayTrials{MemoryStore: subjective.NewMemoryStore()}
			receipts := &batchReplayReceipts{MemoryStore: idempotency.NewMemoryStore()}
			stores.Identity.Auth, stores.Grading.Subjective, stores.Idempotency = identities, trials, receipts
			identities.AddUser(auth.UserWithPassword{User: auth.User{
				ID: actorID, TenantID: tenantID, Username: "manager", Status: "active",
				Roles: []string{"school_admin"}, Permissions: []string{"grading:manage"},
				DataScope: map[string]any{"school_admin": map[string]any{"scope": "school", "school_id": "school-a"}},
			}, SchoolID: "school-a"})
			if _, err := identities.CreateSession(t.Context(), auth.CreateSessionInput{
				TenantID: tenantID, UserID: actorID, TokenHash: auth.HashToken(session), ExpiresAt: time.Now().Add(time.Hour),
			}); err != nil {
				t.Fatal(err)
			}
			const runID = "run-1"
			value := subjective.ContextForTest("short_answer", 10, "合成答案", nil)
			value.AssessmentSnapshot.ScoringPolicySnapshot.Mode = assessment.ScoringAIAssist
			trialInput := subjective.CreateTrialInput{CommandID: "test-trial", QuestionID: value.Question.ID}
			segmentIDs := make([]string, 0, 6)
			for index := range 6 {
				segmentID := fmt.Sprintf("segment-%d", index)
				trials.AddContext(tenantID, segmentID, value)
				segmentIDs = append(segmentIDs, segmentID)
				if index < 5 {
					trialInput.Samples = append(trialInput.Samples, subjective.TrialSampleInput{SegmentID: segmentID, HumanScore: float64(index)})
				}
			}
			trialInput.Samples[0].Roles = []string{"representative", "boundary", "incomplete_evidence"}
			trials.BindScoringTrialRun(tenantID, runID, segmentIDs)
			policy := subjective.NormalizePolicy(subjective.ModelPolicy{})
			trial, err := trials.CreateScoringTrial(t.Context(), tenantID, actorID, runID, trialInput, policy)
			if err != nil {
				t.Fatal(err)
			}
			boundary := auth.ResourceBoundary{TenantID: tenantID, SchoolID: "school-a", ExamID: value.Question.ExamID}
			identities.AddResourceBoundary("subjective_grading_batch", trial.SampleBatchID, boundary)
			cfg := config.Config{Service: config.ServiceConfig{Name: "subjective-batch-replay", Environment: "test"}}
			router := NewRouterWithApplicationStores(cfg, logger.New(io.Discard, "error"), nil, files.NewMemoryObjectStorage(), stores)
			path := "/api/v1/subjective-grading-batches/" + trial.SampleBatchID + "/enqueue"
			post := func(key, body string, status int, errorCode string, replay bool, begins, trialChecks int) *httptest.ResponseRecorder {
				t.Helper()
				priorLookups, priorBegins, priorTrialChecks := identities.lookups, receipts.begins, trials.authorizations
				request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				request.Header.Set("Authorization", "Bearer "+session)
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set(idempotency.Header, key)
				response := httptest.NewRecorder()
				router.ServeHTTP(response, request)
				if replayed := response.Header().Get("Idempotency-Replayed") == "true"; response.Code != status || replayed != replay || response.Header().Get(httpx.ErrorCodeHeader) != errorCode {
					t.Fatalf("key %q body %q: status=%d replay=%t response=%s", key, body, response.Code, replayed, response.Body)
				}
				if identities.lookups-priorLookups != 1 || receipts.begins-priorBegins != begins || trials.authorizations-priorTrialChecks != trialChecks {
					t.Fatalf("key %q body %q: boundary lookups=%d begins=%d trial checks=%d", key, body, identities.lookups-priorLookups, receipts.begins-priorBegins, trials.authorizations-priorTrialChecks)
				}
				return response
			}

			const key = "sample-enqueue"
			first := post(key, `{}`, http.StatusOK, "", false, 1, 1)
			var original struct {
				Tasks []workerruntime.Task `json:"tasks"`
			}
			if err := json.Unmarshal(first.Body.Bytes(), &original); err != nil || len(original.Tasks) != len(trialInput.Samples) {
				t.Fatalf("original receipt must contain the real sample tasks: %v %s", err, first.Body)
			}
			if replay := post(key, `{}`, http.StatusOK, "", true, 1, 1); replay.Body.String() != first.Body.String() {
				t.Fatalf("active trial changed the original receipt: %s", replay.Body)
			}
			otherSchool := boundary
			otherSchool.SchoolID = "school-b"
			identities.AddResourceBoundary("subjective_grading_batch", trial.SampleBatchID, otherSchool)
			post(key, `{}`, http.StatusForbidden, "access_scope_forbidden", false, 0, 0)
			identities.AddResourceBoundary("subjective_grading_batch", trial.SampleBatchID, boundary)

			if terminal == "stopped" {
				current, err := trials.ListScoringTrials(t.Context(), tenantID, runID, policy)
				if err != nil || len(current) != 1 {
					t.Fatalf("read active trial: %v %+v", err, current)
				}
				if _, err := trials.DecideScoringTrial(t.Context(), tenantID, actorID, runID, trial.ID, subjective.TrialDecisionInput{
					Decision: "stop", Reason: "复核样本基线", ExpectedRevision: current[0].Revision,
				}, policy); err != nil {
					t.Fatal(err)
				}
			} else {
				value.AnswerVersion = "answer-v2"
				trials.AddContext(tenantID, segmentIDs[0], value)
			}
			// 改正文应先报原来的键冲突；只有匹配原回执的请求才允许刷新试评事实。
			post(key, `{"changed":true}`, http.StatusConflict, "idempotency_key_reused_with_different_request", false, 1, 0)
			denied := post(key, `{}`, http.StatusConflict, "scoring_trial_conflict", false, 1, 1)
			if strings.Contains(denied.Body.String(), original.Tasks[0].ID) {
				t.Fatalf("denied replay disclosed a task: %s", denied.Body)
			}
			batch, err := trials.GetBatch(t.Context(), tenantID, trial.SampleBatchID)
			if err != nil || batch.Status != "cancelled" {
				t.Fatalf("current trial decision did not persist batch cancellation: %v %+v", err, batch)
			}
			current, err := trials.ListScoringTrials(t.Context(), tenantID, runID, policy)
			if err != nil || len(current) != 1 || current[0].Status != terminal {
				t.Fatalf("unexpected final trial: %v %+v", err, current)
			}
			post("new-key", `{}`, http.StatusConflict, "subjective_grading_batch_cancelled", false, 1, 0)
		})
	}
}

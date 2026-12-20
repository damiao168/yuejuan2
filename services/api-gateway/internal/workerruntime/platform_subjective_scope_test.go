package workerruntime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type claimTrackingStore struct {
	*workerruntime.MemoryStore
	calls int
}

func (s *claimTrackingStore) Claim(ctx context.Context, tenantID string, input workerruntime.ClaimInput) ([]workerruntime.Task, error) {
	s.calls++
	return s.MemoryStore.Claim(ctx, tenantID, input)
}

func (s *claimTrackingStore) ClaimAcrossTenants(ctx context.Context, tenantID string, input workerruntime.ClaimInput) ([]workerruntime.Task, error) {
	s.calls++
	return s.MemoryStore.ClaimAcrossTenants(ctx, tenantID, input)
}

func TestNativeSubjectiveQueueReservesNewClaimsForGo(t *testing.T) {
	store := &claimTrackingStore{MemoryStore: workerruntime.NewMemoryStore()}
	task := createSchoolSubjectiveTask(t, store.MemoryStore)
	audit := auth.NewMemoryStore()
	handler := workerruntime.NewHandler(store, audit)
	legacy := auth.User{ID: "platform-subjective-user", TenantID: auth.PlatformTenantID, Roles: []string{auth.RoleSubjectiveGradingWorker}}
	ocr := auth.User{ID: "platform-ocr-user", TenantID: auth.PlatformTenantID, Roles: []string{auth.RoleOCRWorker}}
	claim := func(request *http.Request) *httptest.ResponseRecorder {
		t.Helper()
		recorder := httptest.NewRecorder()
		handler.Claim(recorder, request)
		return recorder
	}

	forbidden := claim(subjectiveClaimRequest(ocr, "subjective-grading", "subjective-grading-worker"))
	if forbidden.Code != http.StatusForbidden || store.calls != 0 {
		t.Fatalf("native queue changed existing authorization: status=%d claims=%d", forbidden.Code, store.calls)
	}
	missingInstance := httptest.NewRequest(http.MethodPost, "/api/v1/internal/worker/tasks/claim",
		bytes.NewBufferString(`{"queue_name":"subjective-grading","worker_service":"subjective-grading-worker"}`))
	missingInstance = missingInstance.WithContext(auth.WithUser(missingInstance.Context(), legacy))
	if response := claim(missingInstance); response.Code != http.StatusBadRequest || store.calls != 0 {
		t.Fatalf("native queue changed claim validation: status=%d claims=%d", response.Code, store.calls)
	}
	empty := claim(subjectiveClaimRequest(legacy, "subjective-grading", "subjective-grading-worker"))
	var response struct {
		Tasks []workerruntime.Task `json:"tasks"`
	}
	if empty.Code != http.StatusOK || json.Unmarshal(empty.Body.Bytes(), &response) != nil ||
		response.Tasks == nil || len(response.Tasks) != 0 || store.calls != 0 || len(audit.Audits()) != 0 {
		t.Fatalf("legacy polling must return an empty array without touching the queue: status=%d claims=%d body=%s", empty.Code, store.calls, empty.Body)
	}
	queued, err := store.Get(t.Context(), task.TenantID, task.ID)
	if err != nil || queued.Status != workerruntime.StatusQueued || queued.AttemptCount != 0 {
		t.Fatalf("legacy polling modified the unclaimed task: task=%#v err=%v", queued, err)
	}
	if response := claim(subjectiveClaimRequest(ocr, "ocr", "ocr-worker")); response.Code != http.StatusOK || store.calls != 1 {
		t.Fatalf("native queue intercepted a different service: status=%d claims=%d", response.Code, store.calls)
	}

	// 在存储层构造升级前已持有的租约，当前 HTTP 入口不再允许领取。
	leased := seedLegacySubjectiveLease(t, store.MemoryStore, task)
	heartbeatBody, err := json.Marshal(workerruntime.HeartbeatInput{
		LeaseToken: leased.LeaseToken, WorkerService: leased.WorkerService, WorkerInstanceID: leased.WorkerInstanceID,
		State: workerruntime.StatusRunning, LeaseSeconds: 300,
	})
	if err != nil {
		t.Fatal(err)
	}
	heartbeat := httptest.NewRequest(http.MethodPost, "/api/v1/internal/worker/tasks/"+leased.ID+"/heartbeat", bytes.NewReader(heartbeatBody))
	heartbeat = heartbeat.WithContext(auth.WithUser(heartbeat.Context(), legacy))
	heartbeat.SetPathValue("taskId", leased.ID)
	heartbeat.Header.Set(workerruntime.TaskIDHeader, leased.ID)
	heartbeat.Header.Set(workerruntime.TaskLeaseHeader, leased.LeaseToken)
	heartbeat.Header.Set(workerruntime.WorkerServiceHeader, leased.WorkerService)
	heartbeat.Header.Set(workerruntime.WorkerInstanceIDHeader, leased.WorkerInstanceID)
	heartbeatRecorder := httptest.NewRecorder()
	workerruntime.TaskScope(store)(http.HandlerFunc(handler.Heartbeat)).ServeHTTP(heartbeatRecorder, heartbeat)
	running, err := store.Get(t.Context(), task.TenantID, task.ID)
	if heartbeatRecorder.Code != http.StatusOK || err != nil || running.Status != workerruntime.StatusRunning ||
		running.LeaseToken != leased.LeaseToken || running.AttemptCount != 1 || store.calls != 1 {
		t.Fatalf("cutover interrupted a legacy lease: status=%d task=%#v err=%v claims=%d", heartbeatRecorder.Code, running, err, store.calls)
	}
}

func subjectiveClaimRequest(user auth.User, queue, service string) *http.Request {
	body, _ := json.Marshal(map[string]any{"queue_name": queue, "worker_service": service,
		"worker_instance_id": "platform-subjective-1", "limit": 1, "lease_seconds": 300})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/internal/worker/tasks/claim", bytes.NewReader(body))
	return req.WithContext(auth.WithUser(req.Context(), user))
}

func createSchoolSubjectiveTask(t *testing.T, store *workerruntime.MemoryStore) workerruntime.Task {
	t.Helper()
	task, err := store.CreateTask(t.Context(), runtimeTenantID, "school-actor", workerruntime.CreateTaskInput{
		TaskType: "ai_grade", QueueName: "subjective-grading", SourceType: "subjective_grading_run", SourceID: "school-run-17",
		Payload:              map[string]any{"exam_id": "school-exam", "submission_id": "school-submission"},
		PayloadSchemaVersion: "v1", IdempotencyKey: "school-run-17", MaxAttempts: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func seedLegacySubjectiveLease(t *testing.T, store *workerruntime.MemoryStore, task workerruntime.Task) workerruntime.Task {
	t.Helper()
	claimed, err := store.ClaimAcrossTenants(t.Context(), auth.PlatformTenantID, workerruntime.ClaimInput{
		QueueName: task.QueueName, WorkerService: "subjective-grading-worker", WorkerInstanceID: "platform-subjective-1", LeaseSeconds: 300, Limit: 1,
	})
	if err != nil || len(claimed) != 1 || claimed[0].ID != task.ID || claimed[0].LeaseToken == "" {
		t.Fatalf("seed upgrade lease: %v %v", claimed, err)
	}
	return claimed[0]
}

func TestPlatformSubjectiveWorkerKeepsFailureAndResultLeaseScope(t *testing.T) {
	store := workerruntime.NewMemoryStore()
	task := createSchoolSubjectiveTask(t, store)
	worker := auth.User{ID: "platform-subjective-user", TenantID: auth.PlatformTenantID, TenantCode: "platform", Roles: []string{"subjective_grading_worker"}}
	claimed := seedLegacySubjectiveLease(t, store, task)

	// 使用与生产 failure/result 相同的租约及来源中间件；请求头不能选择租户或更换评分运行。
	for _, action := range []string{"failure", "result"} {
		for _, boundary := range []string{"valid", "wrong run", "wrong lease"} {
			t.Run(action+"/"+boundary, func(t *testing.T) {
				runID, lease := task.SourceID, claimed.LeaseToken
				if boundary == "wrong run" {
					runID = "other-school-run"
				}
				if boundary == "wrong lease" {
					lease = "forged-lease"
				}
				req := httptest.NewRequest(http.MethodPost, "/api/v1/internal/subjective-grading/runs/"+runID+"/"+action, nil)
				req.SetPathValue("runId", runID)
				req.Header.Set(workerruntime.TaskIDHeader, task.ID)
				req.Header.Set(workerruntime.TaskLeaseHeader, lease)
				req.Header.Set(workerruntime.WorkerServiceHeader, "subjective-grading-worker")
				req.Header.Set(workerruntime.WorkerInstanceIDHeader, "platform-subjective-1")
				req.Header.Set("X-EduGrade-Tenant-ID", "caller-selected-tenant")
				req = req.WithContext(auth.WithUser(req.Context(), worker))
				target := workerruntime.RequireTaskSource("subjective_grading_run", "runId")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					user, _ := auth.UserFromContext(r.Context())
					scope, _ := auth.AccessScopeFromContext(r.Context())
					if user.TenantID != runtimeTenantID || user.ID != "" || user.TenantCode != "" || scope.TenantID != runtimeTenantID ||
						!scope.AssignedOnly || scope.TenantWide || !scope.AllowsExam("school-exam") || scope.AllowsExam("other-exam") {
						t.Fatalf("callback must keep the leased school scope: user=%#v scope=%#v", user, scope)
					}
					w.WriteHeader(http.StatusNoContent)
				}))
				scoped := workerruntime.TaskScope(store)(target)
				if action == "result" {
					scoped = workerruntime.TaskCompletionScope(store)(target)
				}
				rec := httptest.NewRecorder()
				scoped.ServeHTTP(rec, req)
				want := http.StatusForbidden
				if boundary == "valid" {
					want = http.StatusNoContent
				}
				if rec.Code != want {
					t.Fatalf("status=%d, want %d: %s", rec.Code, want, rec.Body.String())
				}
			})
		}
	}
}

func TestSubjectiveCrossTenantClaimDoesNotExpandOtherQueuesOrSchoolUsers(t *testing.T) {
	for _, tc := range []struct {
		name, tenant, role, queue, service string
		wantStatus                         int
	}{
		{"platform subjective cannot OCR", auth.PlatformTenantID, "subjective_grading_worker", "ocr", "ocr-worker", http.StatusForbidden},
		{"platform subjective cannot spoof page service", auth.PlatformTenantID, "subjective_grading_worker", "subjective-grading", "page-processing", http.StatusForbidden},
		{"school subjective stays in own tenant", "other-school", "subjective_grading_worker", "subjective-grading", "subjective-grading-worker", http.StatusOK},
		{"school human stays in own tenant", "other-school", "school_admin", "subjective-grading", "subjective-grading-worker", http.StatusOK},
		{"platform admin receives no worker privilege", auth.PlatformTenantID, "platform_admin", "subjective-grading", "subjective-grading-worker", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := workerruntime.NewMemoryStore()
			task := createSchoolSubjectiveTask(t, store)
			handler := workerruntime.NewHandler(store, auth.NewMemoryStore())
			rec := httptest.NewRecorder()
			handler.Claim(rec, subjectiveClaimRequest(auth.User{ID: "user", TenantID: tc.tenant, Roles: []string{tc.role}}, tc.queue, tc.service))
			if rec.Code != tc.wantStatus {
				t.Fatalf("status=%d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			current, err := store.Get(t.Context(), runtimeTenantID, task.ID)
			if err != nil || current.Status != workerruntime.StatusQueued || current.AttemptCount != 0 {
				t.Fatalf("unauthorized cross-tenant task must remain untouched: %#v %v", current, err)
			}
		})
	}
}

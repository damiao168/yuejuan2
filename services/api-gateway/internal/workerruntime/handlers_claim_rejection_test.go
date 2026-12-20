package workerruntime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type claimRejectionStore struct {
	*workerruntime.MemoryStore
	fail func(context.Context, string, string, workerruntime.FailInput) (workerruntime.Task, error)
}

func (s claimRejectionStore) Fail(ctx context.Context, tenantID, taskID string, input workerruntime.FailInput) (workerruntime.Task, error) {
	return s.fail(ctx, tenantID, taskID, input)
}

func TestClaimExcludesMisqueuedImageQualityDespiteRejectionWriteFailure(t *testing.T) {
	writeFailure := errors.New("synthetic rejection write failure")
	for _, test := range []struct {
		name, taskType, sourceType string
		writeFailure               error
		transferLease              bool
	}{
		{name: "failure recorded", taskType: "image_quality", sourceType: "legacy_run"},
		{name: "failure write unavailable", taskType: "ocr", sourceType: "image_quality_run", writeFailure: writeFailure},
		{name: "lease replaced", taskType: "image_quality", sourceType: "image_quality_run", transferLease: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var log bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })

			store := workerruntime.NewMemoryStore()
			rejected := createOCRClaimTask(t, store, "wrong-queue", test.taskType, test.sourceType, 1)
			normal := createOCRClaimTask(t, store, "normal", "ocr", "ocr_task", 2)
			var originalLease, replacementLease string
			failCalls := 0
			failing := claimRejectionStore{MemoryStore: store, fail: func(ctx context.Context, tenantID, taskID string, input workerruntime.FailInput) (workerruntime.Task, error) {
				failCalls++
				leased, err := store.Get(ctx, runtimeTenantID, rejected.ID)
				if err != nil || tenantID != runtimeTenantID || taskID != rejected.ID || leased.Status != workerruntime.StatusLeased ||
					leased.LeaseToken == "" || input.LeaseToken != leased.LeaseToken || input.ErrorCode != "quality_queue_invalid" || input.Retryable {
					t.Fatalf("rejection used the wrong task or lease: tenant=%q task=%q code=%q err=%v", tenantID, taskID, input.ErrorCode, err)
				}
				originalLease = leased.LeaseToken
				if test.writeFailure != nil {
					return workerruntime.Task{}, test.writeFailure
				}
				if test.transferLease {
					// 模拟领取提交后、补记写入前旧租约到期，由另一 Worker 接管。
					store.ForceExpireLeaseForTest(rejected.ID)
					tasks, err := store.ClaimAcrossTenants(ctx, auth.PlatformTenantID, workerruntime.ClaimInput{
						QueueName: "ocr", WorkerService: "ocr-worker", WorkerInstanceID: "replacement",
					})
					if err != nil || len(tasks) != 1 || tasks[0].ID != rejected.ID || tasks[0].LeaseToken == originalLease {
						t.Fatalf("replacement claim: tasks=%d err=%v", len(tasks), err)
					}
					replacementLease = tasks[0].LeaseToken
				}
				return store.Fail(ctx, tenantID, taskID, input)
			}}

			audit := auth.NewMemoryStore()
			user := auth.User{ID: auth.PlatformTenantID, TenantID: auth.PlatformTenantID, Roles: []string{auth.RoleOCRWorker}}
			ctx := auth.WithUser(logger.WithRequestID(t.Context(), "claim-rejection-test"), user)
			request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/internal/worker/tasks/claim", strings.NewReader(
				`{"queue_name":"ocr","worker_service":"ocr-worker","worker_instance_id":"original","limit":2,"lease_seconds":300}`,
			))
			response := httptest.NewRecorder()
			workerruntime.NewHandler(failing, audit).Claim(response, request)

			var claim struct {
				Tasks []workerruntime.Task `json:"tasks"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &claim); err != nil || response.Code != http.StatusOK ||
				len(claim.Tasks) != 1 || claim.Tasks[0].ID != normal.ID || claim.Tasks[0].LeaseToken == "" ||
				failCalls != 1 || strings.Contains(response.Body.String(), originalLease) {
				t.Fatalf("unexpected claim response: status=%d tasks=%d fail_calls=%d err=%v", response.Code, len(claim.Tasks), failCalls, err)
			}
			if events := audit.Audits(); len(events) != 1 || events[0].Action != "worker.task_claimed" || events[0].TargetID != normal.ID {
				t.Fatalf("wrong claim audit: %v", events)
			}
			stored, err := store.Get(ctx, runtimeTenantID, rejected.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantError := test.writeFailure
			switch {
			case test.transferLease:
				wantError = workerruntime.ErrLeaseMismatch
				if stored.Status != workerruntime.StatusLeased || stored.LeaseToken != replacementLease || stored.AttemptCount != 2 {
					t.Fatal("rejection modified the replacement lease")
				}
			case wantError != nil:
				if stored.Status != workerruntime.StatusLeased || stored.LeaseToken != originalLease {
					t.Fatal("failed rejection changed the existing lease")
				}
			default:
				if stored.Status != workerruntime.StatusFailed || stored.ErrorCode != "quality_queue_invalid" ||
					len(stored.Attempts) != 1 || stored.Attempts[0].Status != workerruntime.StatusFailed || stored.Attempts[0].ErrorCode != stored.ErrorCode {
					t.Fatal("wrong-queue task and attempt were not marked failed")
				}
				if log.Len() != 0 {
					t.Fatalf("successful rejection logged a failure: %s", log.String())
				}
				return
			}

			var event map[string]any
			if err := json.Unmarshal(log.Bytes(), &event); err != nil || event["msg"] != "worker_claim_rejection_write_failed" ||
				event["request_id"] != "claim-rejection-test" || event["tenant_id"] != runtimeTenantID || event["task_id"] != rejected.ID ||
				event["queue_name"] != "ocr" || event["error_code"] != "quality_queue_invalid" || event["error"] != wantError.Error() ||
				strings.Contains(log.String(), originalLease) || (replacementLease != "" && strings.Contains(log.String(), replacementLease)) {
				t.Fatalf("unexpected rejection diagnostic: %s, err=%v", log.String(), err)
			}
		})
	}
}

func createOCRClaimTask(t *testing.T, store workerruntime.Store, key, taskType, sourceType string, priority int) workerruntime.Task {
	t.Helper()
	task, err := store.CreateTask(t.Context(), runtimeTenantID, "school-actor", workerruntime.CreateTaskInput{
		TaskType: taskType, QueueName: "ocr", SourceType: sourceType, SourceID: key, Priority: priority,
		PayloadSchemaVersion: "v1", IdempotencyKey: key,
	})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

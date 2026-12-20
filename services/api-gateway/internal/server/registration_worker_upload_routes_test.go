package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type registrationUploadLeaseStore struct {
	workerruntime.Store
	task workerruntime.Task
}

func (s registrationUploadLeaseStore) AuthorizeLease(_ context.Context, id, token, service, instance string) (workerruntime.Task, error) {
	task := s.task
	if task.ID != id || task.LeaseToken != token || task.WorkerService != service || task.WorkerInstanceID != instance {
		return workerruntime.Task{}, workerruntime.ErrLeaseMismatch
	}
	return task, nil
}

func TestRegistrationUploadRoutesRequireCurrentWorkerSource(t *testing.T) {
	const tenant = "tenant-1"
	const runID = "44000000-0000-4000-8000-000000000030"
	const otherRunID = "44000000-0000-4000-8000-000000000031"
	const intentID = "44000000-0000-4000-8000-000000000032"
	const workerInstance = "registration-fixture"
	identities := testAuthStoreWithPermissions(t, []string{auth.PermissionWorkerExecute})
	password, err := auth.HashPassword("secret123")
	if err != nil {
		t.Fatal(err)
	}
	identities.AddUser(auth.UserWithPassword{User: auth.User{
		ID: "registration-worker", Username: "registration-worker", Status: "active", TenantID: tenant, TenantCode: "demo",
		Roles: []string{auth.RolePageProcessingWorker}, Permissions: []string{auth.PermissionWorkerExecute},
		DataScope: map[string]any{"scope": "service"},
	}, PasswordHash: password})
	stores := NewMemoryApplicationStores()
	stores.Identity.Auth = identities
	// 正式配准由领域事务建任务，通用内存创建器拒绝保留类型。在路由夹具直接提供一份活动租约。
	expiry := time.Now().Add(time.Minute)
	task := workerruntime.Task{
		ID: "registration-task", TenantID: tenant, TaskType: "page_registration", SourceType: "page_registration_run", SourceID: runID,
		QueueName: "page-processing", WorkerService: "page-processing", WorkerInstanceID: workerInstance,
		LeaseToken: "registration-fixture-lease", Status: workerruntime.StatusLeased, AttemptCount: 1, LeaseExpiresAt: &expiry,
	}
	stores.Capture.WorkerRuntime = registrationUploadLeaseStore{Store: stores.Capture.WorkerRuntime, task: task}
	router := NewRouterWithApplicationStores(testConfig(), logger.New(io.Discard, "error"), nil, nil, stores)
	workerToken := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "",
		`{"tenant_code":"demo","username":"registration-worker","password":"secret123","client_type":"service"}`, http.StatusOK), "access_token")
	humanToken := serverLogin(t, router)
	const base = "/api/v1/internal/page-registration-runs/"
	for _, suffix := range []string{"/upload-intents", "/upload-intents/" + intentID + "/commit"} {
		t.Run(suffix, func(t *testing.T) {
			for _, test := range []struct {
				name, target, token, lease, instance, errorCode string
				status                                          int
			}{
				{"human", runID, humanToken, task.LeaseToken, workerInstance, "worker_identity_required", http.StatusForbidden},
				{"other_run", otherRunID, workerToken, task.LeaseToken, workerInstance, "worker_scope_forbidden", http.StatusForbidden},
				{"wrong_instance", runID, workerToken, task.LeaseToken, "wrong-instance", "worker_scope_forbidden", http.StatusForbidden},
				{"wrong_lease", runID, workerToken, "wrong-lease", workerInstance, "worker_scope_forbidden", http.StatusForbidden},
				{"valid_worker", runID, workerToken, task.LeaseToken, workerInstance, "registration_upload_unavailable", http.StatusNotImplemented},
			} {
				t.Run(test.name, func(t *testing.T) {
					body := story056JSON(t, map[string]string{"lease_token": task.LeaseToken})
					req := httptest.NewRequest(http.MethodPost, base+test.target+suffix, strings.NewReader(body))
					req.Header.Set("Authorization", "Bearer "+test.token)
					req.Header.Set(workerruntime.TaskIDHeader, task.ID)
					req.Header.Set(workerruntime.TaskLeaseHeader, test.lease)
					req.Header.Set(workerruntime.WorkerServiceHeader, "page-processing")
					req.Header.Set(workerruntime.WorkerInstanceIDHeader, test.instance)
					req.Header.Set("Idempotency-Key", "unused-generic-key")
					rec := httptest.NewRecorder()
					router.ServeHTTP(rec, req)
					if rec.Code != test.status || !strings.Contains(rec.Body.String(), test.errorCode) {
						t.Fatalf("route exposed or hid the wrong capability: %d %s", rec.Code, rec.Body)
					}
				})
			}
		})
	}
}

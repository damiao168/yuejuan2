package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type workerTicketStorage struct {
	*files.MemoryObjectStorage
	calls       int
	bucket, key string
	deadline    time.Time
	fail        bool
}

func (s *workerTicketStorage) PresignDownload(_ context.Context, bucket, key string, deadline time.Time) (string, time.Time, error) {
	s.calls++
	s.bucket, s.key, s.deadline = bucket, key, deadline
	if s.fail {
		return "", time.Time{}, files.ErrStorageFailure
	}
	return "https://minio.internal:9000/private-fixture/scan.pdf?signature=fake", deadline.Truncate(time.Second), nil
}

func TestWorkerDownloadTicketRequiresCurrentLeaseAndExactFile(t *testing.T) {
	const tenant = "tenant-1"
	const school = "school-1"
	const checksum = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	const bucket = "private-fixture"
	ctx := t.Context()
	stores := NewMemoryApplicationStores()
	identities := testAuthStoreWithPermissions(t, []string{"file:manage", auth.PermissionWorkerExecute})
	workerPassword, err := auth.HashPassword("secret123")
	if err != nil {
		t.Fatal(err)
	}
	for _, worker := range []struct{ username, role, tenant, tenantCode string }{
		{"reader", auth.RoleOCRWorker, tenant, "demo"},
		{"wrong-role", auth.RolePageProcessingWorker, tenant, "demo"},
		{"wrong-tenant", auth.RoleOCRWorker, "tenant-2", "other"},
	} {
		identities.AddUser(auth.UserWithPassword{User: auth.User{
			ID: worker.username, Username: worker.username, Status: "active", TenantID: worker.tenant, TenantCode: worker.tenantCode,
			Roles: []string{worker.role}, Permissions: []string{auth.PermissionWorkerExecute}, DataScope: map[string]any{"scope": "service"},
		}, PasswordHash: workerPassword})
	}
	stores.Identity.Auth = identities
	fileStore := files.NewMemoryStore()
	stores.Exam.Files = fileStore
	objects := &workerTicketStorage{MemoryObjectStorage: files.NewMemoryObjectStorage()}
	addAsset := func(tenantID, schoolID, key, digest string, pending bool) string {
		t.Helper()
		input := files.CreateAssetInput{
			TenantID: tenantID, SchoolID: schoolID, OwnerType: "capture_batch", OwnerID: key,
			OriginalName: key, ContentType: "application/pdf", SizeBytes: 3,
			HashSHA256: digest, StorageBucket: bucket, StorageKey: key,
		}
		var asset files.FileAsset
		var createErr error
		if pending {
			asset, createErr = fileStore.CreatePending(ctx, input)
		} else {
			asset, createErr = fileStore.Create(ctx, input)
		}
		if createErr != nil {
			t.Fatal(createErr)
		}
		return asset.ID
	}
	assigned := addAsset(tenant, school, "scan.pdf", strings.ToUpper(checksum), false)
	unassigned := addAsset(tenant, school, "same-school.pdf", checksum, false)
	foreign := addAsset("tenant-2", "school-2", "other-tenant.pdf", checksum, false)
	legacy := addAsset(tenant, school, "legacy.pdf", "old-hash", false)
	pending := addAsset(tenant, school, "pending.pdf", checksum, true)
	if err := objects.Put(ctx, bucket, "legacy.pdf", strings.NewReader("abc"), 3, "application/pdf"); err != nil {
		t.Fatal(err)
	}
	claim := func(source string, duration int) workerruntime.Task {
		t.Helper()
		_, createErr := stores.Capture.WorkerRuntime.CreateTask(ctx, tenant, "user-1", workerruntime.CreateTaskInput{
			TaskType: "ocr", QueueName: "ocr", SourceType: "ocr_task", SourceID: source,
			Payload: map[string]any{"source_file_asset_id": assigned, "legacy_file_asset_id": legacy,
				"foreign_file_asset_id": foreign, "pending_file_asset_id": pending, "school_id": school},
			PayloadSchemaVersion: "v1", IdempotencyKey: source, MaxAttempts: 3,
		})
		if createErr != nil {
			t.Fatal(createErr)
		}
		claimed, claimErr := stores.Capture.WorkerRuntime.Claim(ctx, tenant, workerruntime.ClaimInput{
			QueueName: "ocr", WorkerService: "ocr-worker", WorkerInstanceID: "download-ticket-worker", Limit: 1, LeaseSeconds: duration,
		})
		if claimErr != nil || len(claimed) != 1 {
			t.Fatalf("claim worker task: %v (%d tasks)", claimErr, len(claimed))
		}
		return claimed[0]
	}
	shortTask, longTask := claim("short-ticket-lease", 45), claim("long-ticket-lease", 300)
	router := NewRouterWithApplicationStores(testConfig(), logger.New(io.Discard, "error"), nil, objects, stores)
	loginWorker := func(username, tenantCode string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"tenant_code": tenantCode, "username": username, "password": "secret123", "client_type": "service"})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token", strings.NewReader(string(body)))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var result struct {
			AccessToken string `json:"access_token"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.AccessToken == "" {
			t.Fatalf("service login failed: %d %s", rec.Code, rec.Body.String())
		}
		return result.AccessToken
	}
	reader := loginWorker("reader", "demo")
	request := func(method, path, token, lease string, task workerruntime.Task) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		// 即使调用方复用幂等键，撤销前的票据也不能被通用响应缓存重放。
		req.Header.Set("Idempotency-Key", "same-ticket-request")
		req.Header.Set(workerruntime.TaskIDHeader, task.ID)
		req.Header.Set(workerruntime.TaskLeaseHeader, lease)
		req.Header.Set(workerruntime.WorkerServiceHeader, task.WorkerService)
		req.Header.Set(workerruntime.WorkerInstanceIDHeader, task.WorkerInstanceID)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	issue := func(fileID, token, lease string, task workerruntime.Task) *httptest.ResponseRecorder {
		return request(http.MethodPost, "/api/v1/internal/worker/files/"+fileID+"/download-ticket", token, lease, task)
	}
	for _, test := range []struct {
		name, fileID, token, lease string
		status                     int
		errorCode                  string
	}{
		{"no bearer", assigned, "", shortTask.LeaseToken, http.StatusUnauthorized, "unauthenticated"},
		{"human has permissions", assigned, serverLogin(t, router), shortTask.LeaseToken, http.StatusForbidden, "worker_identity_required"},
		{"other queue role", assigned, loginWorker("wrong-role", "demo"), shortTask.LeaseToken, http.StatusForbidden, "worker_scope_forbidden"},
		{"foreign worker tenant", assigned, loginWorker("wrong-tenant", "other"), shortTask.LeaseToken, http.StatusForbidden, "worker_scope_forbidden"},
		{"school alone grants no ticket", unassigned, reader, shortTask.LeaseToken, http.StatusForbidden, "worker_scope_forbidden"},
		{"foreign asset in lease payload", foreign, reader, shortTask.LeaseToken, http.StatusForbidden, "file_access_forbidden"},
		{"missing lease", assigned, reader, "", http.StatusForbidden, "worker_scope_forbidden"},
		{"forged lease", assigned, reader, "forged", http.StatusForbidden, "worker_scope_forbidden"},
		{"unready asset", pending, reader, shortTask.LeaseToken, http.StatusConflict, "file_not_active"},
		{"legacy digest", legacy, reader, shortTask.LeaseToken, http.StatusNotImplemented, "file_download_ticket_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			rec := issue(test.fileID, test.token, test.lease, shortTask)
			if rec.Code != test.status || !strings.Contains(rec.Body.String(), test.errorCode) || objects.calls != 0 {
				t.Fatalf("expected %d %s without signing, got %d %s (%d signer calls)", test.status, test.errorCode, rec.Code, rec.Body.String(), objects.calls)
			}
		})
	}
	if rec := request(http.MethodGet, "/api/v1/files/"+legacy+"/download", reader, shortTask.LeaseToken, shortTask); rec.Code != http.StatusOK || rec.Body.String() != "abc" {
		t.Fatalf("legacy gateway download failed: %d %s", rec.Code, rec.Body.String())
	}

	for _, task := range []workerruntime.Task{shortTask, longTask} {
		before := time.Now()
		rec := issue(assigned, reader, task.LeaseToken, task)
		maxDeadline := time.Now().Add(120 * time.Second)
		var result struct {
			URL       string    `json:"url"`
			SHA256    string    `json:"sha256"`
			SizeBytes int64     `json:"size_bytes"`
			ExpiresAt time.Time `json:"expires_at"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil || !strings.HasPrefix(result.URL, "https://") ||
			result.SHA256 != checksum || result.SizeBytes != 3 || !result.ExpiresAt.After(before) ||
			result.ExpiresAt.After(*task.LeaseExpiresAt) || result.ExpiresAt.After(maxDeadline) ||
			rec.Header().Get("Cache-Control") != "private, no-store, no-transform" ||
			objects.bucket != bucket || objects.key != "scan.pdf" {
			t.Fatalf("ticket did not bind the asset and expiry: %d %s", rec.Code, rec.Body.String())
		}
	}
	if objects.calls != 2 {
		t.Fatalf("expected two authorized presigns, got %d", objects.calls)
	}
	if _, err := stores.Capture.WorkerRuntime.Cancel(ctx, tenant, shortTask.ID); err != nil {
		t.Fatal(err)
	}
	if rec := issue(assigned, reader, shortTask.LeaseToken, shortTask); rec.Code != http.StatusForbidden || objects.calls != 2 {
		t.Fatalf("cancelled lease returned %d with %d signing calls", rec.Code, objects.calls)
	}
	objects.fail = true
	if rec := issue(assigned, reader, longTask.LeaseToken, longTask); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "file_download_ticket_failed") {
		t.Fatalf("signing failure returned %d %s", rec.Code, rec.Body.String())
	}
}

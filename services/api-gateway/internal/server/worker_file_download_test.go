package server

import (
	"crypto/sha256"
	"encoding/hex"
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

func TestWorkerFileDownloadIntegrityRetainsCurrentLeaseRequirement(t *testing.T) {
	const tenant = "tenant-1"
	const content = "abc"
	const digest = "sha-256=:ungWv48Bz+pBQUDeXa4iI7ADYaOWF3qctBD/YfIAFa0=:"
	ctx := t.Context()
	stores := NewMemoryApplicationStores()
	stores.Identity.Auth = testWorkerAuthStore(t, []string{auth.PermissionWorkerExecute})
	objects := files.NewMemoryObjectStorage()
	sum := sha256.Sum256([]byte(content))
	addAsset := func(key, hash, owner string, present bool) string {
		t.Helper()
		asset, err := stores.Exam.Files.Create(ctx, files.CreateAssetInput{
			TenantID: tenant, OwnerType: "capture_batch", OwnerID: key,
			OriginalName: "scan.pdf", ContentType: "application/pdf", SizeBytes: int64(len(content)),
			HashSHA256: hash, StorageBucket: "test-files", StorageKey: key, UploadedBy: owner,
		})
		if err != nil {
			t.Fatal(err)
		}
		if present {
			if err := objects.Put(ctx, asset.StorageBucket, key, strings.NewReader(content), asset.SizeBytes, asset.ContentType); err != nil {
				t.Fatal(err)
			}
		}
		return asset.ID
	}
	checksum := hex.EncodeToString(sum[:])
	assigned := addAsset("source", checksum, "", true)
	unassigned := addAsset("unassigned", checksum, "", true)
	legacy := addAsset("legacy", "old-hash", "", true)
	missing := addAsset("missing", checksum, "", false)
	browserOwned := addAsset("browser-upload", checksum, "user-1", true)
	_, err := stores.Capture.WorkerRuntime.CreateTask(ctx, tenant, "user-1", workerruntime.CreateTaskInput{
		TaskType: "ocr", QueueName: "ocr", SourceType: "ocr_task", SourceID: "download-check",
		Payload:              map[string]any{"source_file_asset_id": assigned, "legacy_file_asset_id": legacy, "missing_file_asset_id": missing},
		PayloadSchemaVersion: "v1", IdempotencyKey: "download-check", MaxAttempts: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := stores.Capture.WorkerRuntime.Claim(ctx, tenant, workerruntime.ClaimInput{
		QueueName: "ocr", WorkerService: "ocr-worker", WorkerInstanceID: "download-worker", Limit: 1, LeaseSeconds: 300,
	})
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim worker task: %v (%d tasks)", err, len(claimed))
	}
	task := claimed[0]
	router := NewRouterWithApplicationStores(testConfig(), logger.New(io.Discard, "error"), nil, objects, stores)
	token := serverWorkerLogin(t, router)
	download := func(method, fileID, leaseToken string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/files/"+fileID+"/download", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(workerruntime.TaskIDHeader, task.ID)
		req.Header.Set(workerruntime.TaskLeaseHeader, leaseToken)
		req.Header.Set(workerruntime.WorkerServiceHeader, task.WorkerService)
		req.Header.Set(workerruntime.WorkerInstanceIDHeader, task.WorkerInstanceID)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	for _, test := range []struct {
		name, method, fileID, leaseToken, wantDigest string
		wantStatus                                   int
	}{
		{"assigned", http.MethodGet, assigned, task.LeaseToken, digest, http.StatusOK},
		{"legacy", http.MethodGet, legacy, task.LeaseToken, "", http.StatusOK},
		{"head", http.MethodHead, assigned, task.LeaseToken, "", http.StatusOK},
		{"storage error", http.MethodGet, missing, task.LeaseToken, "", http.StatusBadGateway},
		{"other file", http.MethodGet, unassigned, task.LeaseToken, "", http.StatusForbidden},
		{"missing lease", http.MethodGet, assigned, "", "", http.StatusForbidden},
		{"forged lease", http.MethodGet, assigned, "invalid", "", http.StatusForbidden},
		{"head other file", http.MethodHead, unassigned, task.LeaseToken, "", http.StatusForbidden},
		{"head missing lease", http.MethodHead, assigned, "", "", http.StatusForbidden},
		{"head wrong lease", http.MethodHead, assigned, "invalid", "", http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			rec := download(test.method, test.fileID, test.leaseToken)
			if got := rec.Header().Get("Content-Digest"); rec.Code != test.wantStatus || got != test.wantDigest {
				t.Fatalf("download returned status=%d digest=%q", rec.Code, got)
			}
			if test.method != http.MethodGet || rec.Code != http.StatusOK {
				if got := rec.Header().Get("Cache-Control"); got != "" {
					t.Fatalf("response without file content set Cache-Control=%q", got)
				}
				return
			}
			if rec.Body.String() != content || rec.Header().Get("Content-Length") != "3" || rec.Header().Get("Cache-Control") != "private, no-store, no-transform" {
				t.Fatalf("worker response body or headers: %q %v", rec.Body.String(), rec.Header())
			}
		})
	}

	// 取消后立即用原租约重发同一请求，覆盖租约截止时间前的撤销。
	if task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.After(time.Now()) {
		t.Fatal("test lease expired before cancellation")
	}
	if _, err := stores.Capture.WorkerRuntime.Cancel(ctx, tenant, task.ID); err != nil {
		t.Fatal(err)
	}
	if rec := download(http.MethodGet, assigned, task.LeaseToken); rec.Code != http.StatusForbidden || rec.Header().Get("Content-Digest") != "" {
		t.Fatalf("cancelled lease returned %d with digest %q", rec.Code, rec.Header().Get("Content-Digest"))
	}

	// 浏览器 HEAD 走普通对象授权。它不携带任务标头，仍可在同一路由读取文件元数据。
	stores.Identity.Auth = testAuthStoreWithPermissions(t, []string{"file:manage"})
	humanRouter := NewRouterWithApplicationStores(testConfig(), logger.New(io.Discard, "error"), nil, objects, stores)
	humanToken := serverLogin(t, humanRouter)
	service := httptest.NewServer(humanRouter)
	defer service.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, service.URL+"/api/v1/files/"+browserOwned+"/download", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+humanToken)
	resp, err := service.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || len(body) != 0 || resp.ContentLength != 3 {
		t.Fatalf("browser HEAD returned %d length=%d body=%q err=%v", resp.StatusCode, resp.ContentLength, body, err)
	}
}

package capture

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type decodeUploadHTTPStore struct {
	Store
	prepare func(DecodeUploadLease, DecodeUploadInput) (DecodeUploadIntent, error)
	read    func(DecodeUploadLease, string) (DecodeUploadIntent, error)
	verify  func(DecodeUploadLease, string) (DecodeUploadIntent, error)
}

func (s decodeUploadHTTPStore) PrepareDecodeUpload(_ context.Context, lease DecodeUploadLease, input DecodeUploadInput) (DecodeUploadIntent, error) {
	return s.prepare(lease, input)
}

func (s decodeUploadHTTPStore) ReadDecodeUpload(_ context.Context, lease DecodeUploadLease, id string) (DecodeUploadIntent, error) {
	return s.read(lease, id)
}

func (s decodeUploadHTTPStore) VerifyDecodeUpload(_ context.Context, lease DecodeUploadLease, id string) (DecodeUploadIntent, error) {
	return s.verify(lease, id)
}

type decodeUploadHTTPStorage struct {
	presign func(files.FileAsset, time.Time) (files.SignedWorkerUpload, error)
	verify  func(files.FileAsset) (bool, error)
}

func (s decodeUploadHTTPStorage) SupportsWorkerDirectUpload() bool { return true }

func (s decodeUploadHTTPStorage) PresignWorkerUpload(_ context.Context, asset files.FileAsset, deadline time.Time) (files.SignedWorkerUpload, error) {
	return s.presign(asset, deadline)
}

func (s decodeUploadHTTPStorage) VerifyWorkerUpload(_ context.Context, asset files.FileAsset) (bool, error) {
	return s.verify(asset)
}

const decodeHTTPIntentID = "44000000-0000-4000-8000-000000000009"
const decodeHTTPDigest = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func validDecodeHTTPCapability() workerruntime.Task {
	expires := time.Now().Add(2 * time.Minute).UTC()
	return workerruntime.Task{
		ID: "decode-task", TenantID: "tenant", SourceID: "capture-file", SourceType: "capture_file",
		TaskType: "capture_file_decode", QueueName: "page-processing", WorkerService: "page-processing",
		Status: workerruntime.StatusRunning, WorkerInstanceID: "decode-instance", AttemptCount: 3,
		LeaseToken: "decode-token", LeaseExpiresAt: &expires,
	}
}

func decodeHTTPRequest(task workerruntime.Task, payload string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload))
	r.SetPathValue("fileId", "capture-file")
	r.SetPathValue("intentId", decodeHTTPIntentID)
	r.Header.Set(workerruntime.WorkerInstanceIDHeader, "decode-instance")
	ctx := auth.WithUser(r.Context(), auth.User{TenantID: "tenant", Roles: []string{auth.RolePageProcessingWorker}})
	return r.WithContext(workerruntime.WithTaskCapability(ctx, task))
}

func TestPrepareCaptureDecodeUploadBoundsTicketAndReplaysVerifiedIntent(t *testing.T) {
	task := validDecodeHTTPCapability()
	intent := DecodeUploadIntent{
		Asset: files.FileAsset{
			ID: decodeHTTPIntentID, StorageBucket: "private-pages", StorageKey: "server-assigned",
			HashSHA256: decodeHTTPDigest, SizeBytes: 17, ContentType: "image/png",
		},
		ExpiresAt: task.LeaseExpiresAt.Add(-30 * time.Second),
	}
	expectedLease := DecodeUploadLease{
		TenantID: task.TenantID, FileID: task.SourceID, TaskID: task.ID, Token: task.LeaseToken,
		InstanceID: task.WorkerInstanceID, AttemptNo: task.AttemptCount,
	}
	store := decodeUploadHTTPStore{prepare: func(lease DecodeUploadLease, input DecodeUploadInput) (DecodeUploadIntent, error) {
		expectedInput := DecodeUploadInput{Bucket: "private-pages", SHA256: decodeHTTPDigest, SizeBytes: 17, SourceIndex: 2, Width: 750, Height: 1000}
		if lease != expectedLease || input != expectedInput {
			t.Fatal("prepared intent did not use the durable lease and expected metadata")
		}
		return intent, nil
	}}
	signCount := 0
	objects := decodeUploadHTTPStorage{presign: func(asset files.FileAsset, deadline time.Time) (files.SignedWorkerUpload, error) {
		signCount++
		if asset.ID != intent.Asset.ID || asset.StorageKey != intent.Asset.StorageKey || !deadline.Equal(intent.ExpiresAt) {
			t.Fatal("ticket does not use the database object or the earlier intent deadline")
		}
		return files.SignedWorkerUpload{
			URL: "https://storage.example.invalid/signed-object", ExpiresAt: deadline,
			Headers: map[string]string{"If-None-Match": "*", "Content-Type": "image/png", "Content-Length": "17", "x-amz-checksum-sha256": "signed-digest"},
		}, nil
	}}
	h := NewHandler(store, nil, nil, nil, nil).WithDecodeWorkerUpload(objects, config.FileConfig{Bucket: "private-pages", MaxUploadBytes: 100})
	input := `{"lease_token":"decode-token","source_index":2,"content_type":"image/png","byte_size":17,"sha256":"` + decodeHTTPDigest + `","pixel_width":750,"pixel_height":1000}`

	first := httptest.NewRecorder()
	h.PrepareDecodeUpload(first, decodeHTTPRequest(task, input))
	var reply workerOutputUploadReceipt
	if err := json.Unmarshal(first.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if first.Code != http.StatusCreated || first.Header().Get("Cache-Control") != "private, no-store" || reply.Verified ||
		reply.IntentID != decodeHTTPIntentID || reply.ExpectedSHA256 != decodeHTTPDigest || reply.UploadMethod != http.MethodPut ||
		reply.UploadURL == "" || reply.UploadHeaders["If-None-Match"] != "*" || reply.UploadHeaders["x-amz-checksum-sha256"] != "signed-digest" ||
		reply.ExpiresAt == nil || !reply.ExpiresAt.Equal(intent.ExpiresAt) {
		t.Fatalf("unexpected ticket: %d %s", first.Code, first.Body)
	}

	intent.Verified = true
	replay := httptest.NewRecorder()
	h.PrepareDecodeUpload(replay, decodeHTTPRequest(task, input))
	if replay.Code != http.StatusCreated || signCount != 1 || !strings.Contains(replay.Body.String(), `"verified":true`) ||
		strings.Contains(replay.Body.String(), "upload_url") || strings.Contains(replay.Body.String(), "expires_at") {
		t.Fatalf("verified replay must not mint another ticket: %d %s", replay.Code, replay.Body)
	}
}

func TestCommitCaptureDecodeUploadRechecksLeaseAfterObjectVerification(t *testing.T) {
	task := validDecodeHTTPCapability()
	intent := DecodeUploadIntent{Asset: files.FileAsset{ID: decodeHTTPIntentID, HashSHA256: decodeHTTPDigest}}
	var objectMatches bool
	var writeErr error
	heads, writes := 0, 0
	store := decodeUploadHTTPStore{
		read: func(lease DecodeUploadLease, id string) (DecodeUploadIntent, error) {
			if id != intent.Asset.ID || lease.FileID != task.SourceID || lease.Token != task.LeaseToken || lease.AttemptNo != task.AttemptCount {
				t.Fatal("intent lookup escaped the current source and lease")
			}
			return intent, nil
		},
		verify: func(lease DecodeUploadLease, id string) (DecodeUploadIntent, error) {
			writes++
			if id != intent.Asset.ID || lease.TenantID != task.TenantID || lease.InstanceID != task.WorkerInstanceID {
				t.Fatal("verification did not pass the same durable capability")
			}
			if writeErr == nil {
				intent.Verified = true
			}
			return intent, writeErr
		},
	}
	objects := decodeUploadHTTPStorage{verify: func(asset files.FileAsset) (bool, error) {
		heads++
		if asset.ID != intent.Asset.ID || asset.HashSHA256 != decodeHTTPDigest {
			t.Fatal("object verification did not use the database intent")
		}
		return objectMatches, nil
	}}
	h := NewHandler(store, nil, nil, nil, nil).WithDecodeWorkerUpload(objects, config.FileConfig{Bucket: "private", MaxUploadBytes: 100})
	commit := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.CommitDecodeUpload(w, decodeHTTPRequest(task, `{"lease_token":"decode-token"}`))
		return w
	}
	if w := commit(); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "worker_upload_object_unverified") || writes != 0 {
		t.Fatalf("mismatched object became a verified intent: %d %s", w.Code, w.Body)
	}

	// 模拟存储 HEAD 成功、数据库再次校验时租约已经失效。
	objectMatches = true
	writeErr = workerruntime.ErrLeaseExpired
	if w := commit(); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "capture_worker_lease_invalid") || writes != 1 {
		t.Fatalf("lost lease did not reject verification: %d %s", w.Code, w.Body)
	}

	writeErr = nil
	for range 2 {
		w := commit()
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" ||
			!strings.Contains(w.Body.String(), `"verified":true`) || strings.Contains(w.Body.String(), "upload_url") {
			t.Fatalf("unexpected verified response: %d %s", w.Code, w.Body)
		}
	}
	if heads != 3 || writes != 2 {
		t.Fatalf("verified replay consulted storage again: heads=%d writes=%d", heads, writes)
	}
}

func TestCaptureDecodeUploadRejectsWrongCapabilityBeforeAvailability(t *testing.T) {
	task := validDecodeHTTPCapability()
	for _, test := range []struct {
		name   string
		change func(*workerruntime.Task)
	}{
		{"source", func(task *workerruntime.Task) { task.SourceID = "other-file" }},
		{"type", func(task *workerruntime.Task) { task.TaskType = "page_registration" }},
		{"tenant", func(task *workerruntime.Task) { task.TenantID = "other-tenant" }},
		{"service", func(task *workerruntime.Task) { task.WorkerService = "image-quality-worker" }},
		{"queue", func(task *workerruntime.Task) { task.QueueName = "image-quality" }},
		{"instance", func(task *workerruntime.Task) { task.WorkerInstanceID = "other-instance" }},
		{"token", func(task *workerruntime.Task) { task.LeaseToken = "other-token" }},
		{"completed", func(task *workerruntime.Task) { task.Status = workerruntime.StatusSucceeded }},
		{"expired", func(task *workerruntime.Task) {
			expired := time.Now().Add(-time.Second)
			task.LeaseExpiresAt = &expired
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			bad := task
			test.change(&bad)
			w := httptest.NewRecorder()
			(&Handler{}).PrepareDecodeUpload(w, decodeHTTPRequest(bad, `{"lease_token":"decode-token"}`))
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "worker_scope_forbidden") {
				t.Fatalf("invalid capability accessed direct upload: %d %s", w.Code, w.Body)
			}
		})
	}
	h := &Handler{}
	for _, call := range []http.HandlerFunc{h.PrepareDecodeUpload, h.CommitDecodeUpload} {
		w := httptest.NewRecorder()
		call(w, decodeHTTPRequest(task, `{"lease_token":"decode-token"}`))
		if w.Code != http.StatusNotImplemented || w.Header().Get("Cache-Control") != "private, no-store" ||
			!strings.Contains(w.Body.String(), "capture_decode_upload_unavailable") {
			t.Fatalf("unexpected unavailable response: %d %s", w.Code, w.Body)
		}
	}
}

package capture

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type registrationUploadHTTPStore struct {
	Store
	prepare func(RegistrationUploadLease, RegistrationUploadInput) (DecodeUploadIntent, error)
	read    func(RegistrationUploadLease, string) (DecodeUploadIntent, error)
	verify  func(RegistrationUploadLease, string) (DecodeUploadIntent, error)
}

func (s registrationUploadHTTPStore) PrepareRegistrationUpload(_ context.Context, lease RegistrationUploadLease, input RegistrationUploadInput) (DecodeUploadIntent, error) {
	return s.prepare(lease, input)
}

func (s registrationUploadHTTPStore) ReadRegistrationUpload(_ context.Context, lease RegistrationUploadLease, id string) (DecodeUploadIntent, error) {
	return s.read(lease, id)
}

func (s registrationUploadHTTPStore) VerifyRegistrationUpload(_ context.Context, lease RegistrationUploadLease, id string) (DecodeUploadIntent, error) {
	return s.verify(lease, id)
}

func registrationHTTPCapability() workerruntime.Task {
	task := validDecodeHTTPCapability()
	task.TaskType = "page_registration"
	task.SourceType = "page_registration_run"
	task.SourceID = "registration-run"
	return task
}

func registrationUploadHTTPRequest(task workerruntime.Task, body string) *http.Request {
	r := decodeHTTPRequest(task, body)
	r.SetPathValue("runId", "registration-run")
	return r
}

func TestRegistrationUploadHTTPBindsSlotsAndReturnsVerifiedReplayWithoutTicket(t *testing.T) {
	task := registrationHTTPCapability()
	expectedLease := RegistrationUploadLease{
		TenantID: task.TenantID, RunID: task.SourceID, TaskID: task.ID, Token: task.LeaseToken,
		InstanceID: task.WorkerInstanceID, AttemptNo: task.AttemptCount,
	}
	intent := DecodeUploadIntent{
		Asset:     files.FileAsset{ID: decodeHTTPIntentID, HashSHA256: decodeHTTPDigest, StorageKey: "allocated-output"},
		ExpiresAt: task.LeaseExpiresAt.Add(time.Second),
	}
	var prepared RegistrationUploadInput
	var signs, heads, writes int
	store := registrationUploadHTTPStore{
		prepare: func(lease RegistrationUploadLease, input RegistrationUploadInput) (DecodeUploadIntent, error) {
			if lease != expectedLease || input.Bucket != "configured-bucket" || input.SHA256 != decodeHTTPDigest || input.SizeBytes != 42 {
				t.Fatal("registration intent metadata escaped the current lease or configured bucket")
			}
			prepared = input
			return intent, nil
		},
		read: func(lease RegistrationUploadLease, id string) (DecodeUploadIntent, error) {
			if lease != expectedLease || id != decodeHTTPIntentID {
				t.Fatal("registration lookup was not bound to the active run and attempt")
			}
			return intent, nil
		},
		verify: func(lease RegistrationUploadLease, id string) (DecodeUploadIntent, error) {
			writes++
			if lease != expectedLease || id != decodeHTTPIntentID {
				t.Fatal("confirmation did not retain the same registration lease and intent")
			}
			intent.Verified = true
			return intent, nil
		},
	}
	objects := decodeUploadHTTPStorage{
		presign: func(asset files.FileAsset, deadline time.Time) (files.SignedWorkerUpload, error) {
			signs++
			if asset.StorageKey != intent.Asset.StorageKey || !deadline.Equal(*task.LeaseExpiresAt) {
				t.Fatal("registration ticket used a different key or exceeded the lease")
			}
			return files.SignedWorkerUpload{
				URL: "https://storage.example.invalid/object", ExpiresAt: deadline, Headers: map[string]string{"If-None-Match": "*"},
			}, nil
		},
		verify: func(asset files.FileAsset) (bool, error) {
			heads++
			return asset.ID == intent.Asset.ID && asset.HashSHA256 == decodeHTTPDigest, nil
		},
	}
	h := NewHandler(store, nil, nil, nil, nil).WithRegistrationWorkerUpload(objects, config.FileConfig{Bucket: "configured-bucket", MaxUploadBytes: 100})
	prepare := func(kind, key string) *httptest.ResponseRecorder {
		payload, err := json.Marshal(map[string]any{
			"lease_token": task.LeaseToken, "slot_kind": kind, "slot_key": key,
			"content_type": "image/png", "byte_size": 42, "sha256": decodeHTTPDigest,
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		h.PrepareRegistrationUpload(rec, registrationUploadHTTPRequest(task, string(payload)))
		return rec
	}
	for _, slot := range [][2]string{
		{"registered_page", "page"},
		{"question_crop", "44000000-0000-4000-8000-000000000031"},
		{"grading_group_crop", "共享评分组/A"},
	} {
		rec := prepare(slot[0], slot[1])
		if rec.Code != http.StatusCreated || rec.Header().Get("Cache-Control") != "private, no-store" ||
			!strings.Contains(rec.Body.String(), `"verified":false`) || !strings.Contains(rec.Body.String(), `"upload_method":"PUT"`) ||
			prepared.SlotKind != slot[0] || prepared.SlotKey != slot[1] {
			t.Fatalf("unexpected prepare response for %s: %d %s", slot[0], rec.Code, rec.Body)
		}
	}
	for _, slot := range [][2]string{
		{"registered_page", "another-page"}, {"question_crop", "not-a-uuid"}, {"grading_group_crop", " group"},
		{"grading_group_crop", strings.Repeat("题", 43)}, {"unknown", "page"},
	} {
		if rec := prepare(slot[0], slot[1]); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid slot reached the signer: %d %s", rec.Code, rec.Body)
		}
	}
	for range 2 {
		rec := httptest.NewRecorder()
		h.CommitRegistrationUpload(rec, registrationUploadHTTPRequest(task, `{"lease_token":"decode-token"}`))
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "private, no-store" ||
			!strings.Contains(rec.Body.String(), `"verified":true`) || strings.Contains(rec.Body.String(), "upload_url") {
			t.Fatalf("unexpected verified reply: %d %s", rec.Code, rec.Body)
		}
	}
	if rec := prepare("grading_group_crop", "共享评分组/A"); rec.Code != http.StatusCreated ||
		!strings.Contains(rec.Body.String(), `"verified":true`) || strings.Contains(rec.Body.String(), "upload_url") {
		t.Fatalf("verified registration prepare issued another ticket: %d %s", rec.Code, rec.Body)
	}
	if signs != 3 || heads != 1 || writes != 1 {
		t.Fatalf("unexpected object operations after replay: signs=%d heads=%d writes=%d", signs, heads, writes)
	}
}

func TestRegistrationUploadHTTPRejectsOtherTaskBeforeCapabilityFallback(t *testing.T) {
	task := registrationHTTPCapability()
	handler := &Handler{}
	for _, endpoint := range []http.HandlerFunc{handler.PrepareRegistrationUpload, handler.CommitRegistrationUpload} {
		for _, wrong := range []workerruntime.Task{validDecodeHTTPCapability(),
			func() workerruntime.Task { other := task; other.SourceID = "other-registration"; return other }(),
			func() workerruntime.Task {
				other := task
				other.TaskType = "page_registration_correction"
				return other
			}(),
		} {
			rec := httptest.NewRecorder()
			endpoint(rec, registrationUploadHTTPRequest(wrong, `{"lease_token":"decode-token"}`))
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "worker_scope_forbidden") {
				t.Fatalf("unrelated task reached registration upload: %d %s", rec.Code, rec.Body)
			}
		}
		rec := httptest.NewRecorder()
		endpoint(rec, registrationUploadHTTPRequest(task, `{"lease_token":"decode-token"}`))
		if rec.Code != http.StatusNotImplemented || rec.Header().Get("Cache-Control") != "private, no-store" ||
			!strings.Contains(rec.Body.String(), "registration_upload_unavailable") {
			t.Fatalf("unexpected fallback reply: %d %s", rec.Code, rec.Body)
		}
	}
}

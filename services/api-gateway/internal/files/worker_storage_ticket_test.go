package files

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

const workerFixtureChecksum = "ungWv48Bz+pBQUDeXa4iI7ADYaOWF3qctBD/YfIAFa0="

func TestMinIOWorkerUploadSignatureBindsLengthChecksumAndFirstWrite(t *testing.T) {
	client, err := minio.New("minio.internal:9000", &minio.Options{
		Creds: credentials.NewStaticV4("fixture-key", "fixture-secret", ""), Secure: true, Region: "us-east-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	storage := &MinIOObjectStorage{client: client, trustedResponse: true}
	asset := FileAsset{StorageBucket: workerFixtureBucket, StorageKey: workerFixtureKey, ContentType: "image/png", SizeBytes: 3, HashSHA256: workerFixtureHash}
	deadline := time.Now().Add(time.Minute)
	signed, err := storage.PresignWorkerUpload(t.Context(), asset, deadline)
	if err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse(signed.URL)
	if err != nil {
		t.Fatal(err)
	}
	if target.Scheme != "https" || target.Host != "minio.internal:9000" || target.Path != "/"+workerFixtureBucket+"/"+workerFixtureKey || target.Query().Get("X-Amz-Signature") == "" || signed.ExpiresAt.After(deadline) {
		t.Fatalf("ticket did not preserve its private endpoint, key, signature or deadline: %#v", signed)
	}
	for name, value := range map[string]string{"Content-Type": "image/png", "Content-Length": "3", "If-None-Match": "*", minio.ChecksumSHA256.Key(): workerFixtureChecksum} {
		if signed.Headers[name] != value || !strings.Contains(target.Query().Get("X-Amz-SignedHeaders"), strings.ToLower(name)) {
			t.Errorf("%s value or signed-header binding missing", name)
		}
	}
	if _, err := storage.PresignWorkerUpload(t.Context(), asset, time.Unix(1, 0)); !errors.Is(err, errObjectTicketWindowElapsed) {
		t.Fatalf("expired signature deadline returned %v", err)
	}
	storage.trustedResponse = false
	if _, err := storage.PresignWorkerUpload(t.Context(), asset, deadline); !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("untrusted signature endpoint returned %v", err)
	}
}

func TestVerifyWorkerUploadUsesOnlyTrustedFullObjectHead(t *testing.T) {
	asset := FileAsset{StorageBucket: workerFixtureBucket, StorageKey: workerFixtureKey, ContentType: "image/png", SizeBytes: 3, HashSHA256: workerFixtureHash}
	for _, tc := range []struct {
		name, size, contentType, checksum, checksumMode string
		status                                          int
		want                                            bool
		wantErr                                         error
	}{
		{"full object", "3", "image/png", workerFixtureChecksum, "FULL_OBJECT", http.StatusOK, true, nil},
		{"composite checksum", "3", "image/png", workerFixtureChecksum, "COMPOSITE", http.StatusOK, false, nil},
		{"missing checksum", "3", "image/png", "", "", http.StatusOK, false, nil},
		{"changed length", "4", "image/png", workerFixtureChecksum, "FULL_OBJECT", http.StatusOK, false, nil},
		{"changed type", "3", "application/pdf", workerFixtureChecksum, "FULL_OBJECT", http.StatusOK, false, nil},
		{"object not found", "", "", "", "", http.StatusNotFound, false, nil},
		{"storage access error", "", "", "", "", http.StatusForbidden, false, ErrStorageFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			storage := newTrustedUploadTestStorage(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Query().Has("location") {
					_, _ = io.WriteString(w, `<LocationConstraint>us-east-1</LocationConstraint>`)
					return
				}
				requests.Add(1)
				if r.Method != http.MethodHead || r.URL.Path != "/"+workerFixtureBucket+"/"+workerFixtureKey || r.Header.Get("X-Amz-Checksum-Mode") != "ENABLED" {
					t.Errorf("unexpected object verification operation: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if tc.status == http.StatusOK {
					w.Header().Set("Content-Type", tc.contentType)
					w.Header().Set("Content-Length", tc.size)
					w.Header().Set("Last-Modified", time.Unix(86400, 0).UTC().Format(http.TimeFormat))
					w.Header().Set("ETag", `"worker-fixture"`)
					w.Header().Set(minio.ChecksumSHA256.Key(), tc.checksum)
					w.Header().Set("X-Amz-Checksum-Type", tc.checksumMode)
				}
				w.WriteHeader(tc.status)
			}), "test-app-access", "test-app-secret")
			got, err := storage.VerifyWorkerUpload(t.Context(), asset)
			if got != tc.want || !errors.Is(err, tc.wantErr) || requests.Load() != 1 {
				t.Fatalf("VerifyWorkerUpload = %v, %v after %d requests; want %v, %v after only HEAD", got, err, requests.Load(), tc.want, tc.wantErr)
			}
			invalid := asset
			invalid.HashSHA256 = "not-a-digest"
			if got, err := storage.VerifyWorkerUpload(t.Context(), invalid); got || !errors.Is(err, ErrInvalidFile) || requests.Load() != 1 {
				t.Fatalf("invalid asset invoked storage: got %v, %v after %d requests", got, err, requests.Load())
			}
		})
	}
}

type workerDownloadTestSigner struct {
	ObjectStorage
	sign func(string, string, time.Time) (string, time.Time, error)
}

func (f workerDownloadTestSigner) PresignDownload(_ context.Context, bucket, key string, deadline time.Time) (string, time.Time, error) {
	return f.sign(bucket, key, deadline)
}

func TestWorkerDownloadTicketRequiresLeaseAndCurrentFileScope(t *testing.T) {
	store := NewMemoryStore()
	input := CreateAssetInput{TenantID: workerFixtureTenant, ExamID: workerFixtureExam, OwnerType: "exam", OwnerID: workerFixtureExam,
		OriginalName: "answer.png", ContentType: "image/png", SizeBytes: 3, HashSHA256: workerFixtureHash, StorageBucket: workerFixtureBucket, StorageKey: workerFixtureKey}
	asset, err := store.Create(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	input.HashSHA256 = "not-a-digest"
	legacy, err := store.Create(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	const privateURL = "https://minio.internal/fixture-ticket"
	expired := time.Unix(1, 0).UTC()
	deadline := time.Now().Add(time.Minute).UTC()
	for _, tc := range []struct {
		name, exam, id string
		lease          *time.Time
		alterExpiry    time.Duration
		storageFailure error
		wantStatus     int
		wantSign       bool
	}{
		{"missing lease", workerFixtureExam, asset.ID, nil, 0, nil, http.StatusForbidden, false},
		{"expired lease", workerFixtureExam, asset.ID, &expired, 0, nil, http.StatusForbidden, false},
		{"another exam", workerFixtureRun, asset.ID, &deadline, 0, nil, http.StatusForbidden, false},
		{"missing digest", workerFixtureExam, legacy.ID, &deadline, 0, nil, http.StatusNotImplemented, false},
		{"storage extends signature beyond lease", workerFixtureExam, asset.ID, &deadline, time.Second, nil, http.StatusNotImplemented, true},
		{"storage signing failure", workerFixtureExam, asset.ID, &deadline, 0, ErrStorageFailure, http.StatusBadGateway, true},
		{"active scoped file", workerFixtureExam, asset.ID, &deadline, 0, nil, http.StatusOK, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signed := false
			objects := workerDownloadTestSigner{ObjectStorage: NewMemoryObjectStorage(), sign: func(bucket, key string, expires time.Time) (string, time.Time, error) {
				signed = true
				if bucket != workerFixtureBucket || key != workerFixtureKey || !expires.Equal(deadline) {
					t.Errorf("ticket changed object or exceeded task deadline: %s/%s, %v", bucket, key, expires)
				}
				return privateURL, expires.Add(tc.alterExpiry), tc.storageFailure
			}}
			handler := NewHandler(store, objects, nil, config.FileConfig{})
			ctx := auth.WithUser(t.Context(), auth.User{ID: workerFixtureActor, TenantID: workerFixtureTenant})
			ctx = auth.WithAccessScope(ctx, auth.AccessScope{TenantID: workerFixtureTenant, ActorID: workerFixtureActor, ExamIDs: []string{tc.exam}})
			if tc.lease != nil {
				ctx = workerruntime.WithTaskCapability(ctx, workerruntime.Task{LeaseExpiresAt: tc.lease})
			}
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/worker/files/fixture/ticket", nil)
			req.SetPathValue("fileId", tc.id)
			res := httptest.NewRecorder()
			handler.IssueWorkerDownloadTicket(res, req)
			if res.Code != tc.wantStatus || res.Header().Get("Cache-Control") != workerFileCacheControl || signed != tc.wantSign {
				t.Fatalf("status=%d, signing called=%v, cache=%q body=%s", res.Code, signed, res.Header().Get("Cache-Control"), res.Body.String())
			}
			if res.Code != http.StatusOK {
				if strings.Contains(res.Body.String(), privateURL) {
					t.Fatal("error response exposed private ticket")
				}
				return
			}
			var ticket workerDownloadTicket
			if err := json.Unmarshal(res.Body.Bytes(), &ticket); err != nil || ticket.URL != privateURL || ticket.SHA256 != workerFixtureHash || ticket.SizeBytes != 3 || !ticket.ExpiresAt.Equal(deadline) {
				t.Fatalf("ticket=%#v error=%v", ticket, err)
			}
		})
	}
}

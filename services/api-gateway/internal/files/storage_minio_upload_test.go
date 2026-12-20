package files

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"github.com/minio/minio-go/v7"
)

func TestMinIOUploadVerifiesBeforeActivating(t *testing.T) {
	content := []byte("%PDF-1.4\nanswer\n")
	corrupted := bytes.Repeat([]byte{'x'}, len(content))
	digest := sha256.Sum256(content)
	checksum := base64.StdEncoding.EncodeToString(digest[:])
	wrongDigest := sha256.Sum256(corrupted)
	wrongChecksum := base64.StdEncoding.EncodeToString(wrongDigest[:])
	for _, tc := range []struct {
		name                          string
		initial, readback             []byte
		lifecycle                     string
		headChecksum, checksumMode    string
		headStatus, sizeDelta         int
		checksumUnsupported           bool
		getStatus, repairStatus       int
		wantStatus, puts, heads, gets int
	}{
		{name: "complete checksum", headChecksum: checksum, wantStatus: http.StatusCreated, puts: 1, heads: 1},
		{name: "explicit full checksum", headChecksum: checksum, checksumMode: "FULL_OBJECT", wantStatus: http.StatusCreated, puts: 1, heads: 1},
		{name: "matching pending retry", lifecycle: LifecyclePendingUpload, initial: content, headChecksum: checksum, wantStatus: http.StatusCreated, puts: 1, heads: 1},
		{name: "matching failed retry", lifecycle: LifecycleUploadFailed, initial: content, headChecksum: checksum, wantStatus: http.StatusCreated, puts: 1, heads: 1},
		{name: "recreate missing object", lifecycle: LifecycleMissingObject, headChecksum: checksum, wantStatus: http.StatusCreated, puts: 1, heads: 1},
		{name: "failed missing recovery keeps missing state", lifecycle: LifecycleMissingObject, headStatus: http.StatusForbidden, wantStatus: http.StatusBadGateway, puts: 1, heads: 1},
		{name: "missing checksum", readback: content, wantStatus: http.StatusCreated, puts: 1, heads: 1, gets: 1},
		{name: "multipart checksum suffix", headChecksum: checksum + "-2", readback: content, wantStatus: http.StatusCreated, puts: 1, heads: 1, gets: 1},
		{name: "composite checksum is not a file digest", headChecksum: checksum, checksumMode: "COMPOSITE", readback: corrupted, wantStatus: http.StatusBadGateway, puts: 1, heads: 1, gets: 1},
		{name: "unknown checksum mode", headChecksum: checksum, checksumMode: "UNKNOWN", readback: corrupted, wantStatus: http.StatusBadGateway, puts: 1, heads: 1, gets: 1},
		{name: "malformed checksum", headChecksum: "invalid", readback: content, wantStatus: http.StatusCreated, puts: 1, heads: 1, gets: 1},
		{name: "checksum query unsupported", checksumUnsupported: true, readback: content, wantStatus: http.StatusCreated, puts: 1, heads: 2, gets: 1},
		{name: "readback mismatch", readback: corrupted, wantStatus: http.StatusBadGateway, puts: 1, heads: 1, gets: 1},
		{name: "readback version changed", getStatus: http.StatusPreconditionFailed, wantStatus: http.StatusBadGateway, puts: 1, heads: 1, gets: 1},
		{name: "readback longer than declared", readback: append(bytes.Clone(content), 'x'), wantStatus: http.StatusBadGateway, puts: 1, heads: 1, gets: 1},
		{name: "wrong checksum", headChecksum: wrongChecksum, wantStatus: http.StatusBadGateway, puts: 1, heads: 1},
		{name: "wrong size", headChecksum: checksum, sizeDelta: 1, wantStatus: http.StatusBadGateway, puts: 1, heads: 1},
		{name: "permission denied", headStatus: http.StatusForbidden, wantStatus: http.StatusBadGateway, puts: 1, heads: 1},
		{name: "PUT receipt version changed", headStatus: http.StatusPreconditionFailed, wantStatus: http.StatusBadGateway, puts: 1, heads: 1},
		{name: "repair pending upload", lifecycle: LifecyclePendingUpload, initial: corrupted, readback: corrupted, wantStatus: http.StatusCreated, puts: 2, heads: 2, gets: 1},
		{name: "repair failed upload", lifecycle: LifecycleUploadFailed, initial: corrupted, readback: corrupted, wantStatus: http.StatusCreated, puts: 2, heads: 2, gets: 1},
		{name: "repair size mismatch", lifecycle: LifecycleUploadFailed, initial: corrupted, sizeDelta: 1, wantStatus: http.StatusCreated, puts: 2, heads: 2},
		{name: "repair checksum mismatch", lifecycle: LifecycleUploadFailed, initial: corrupted, headChecksum: wrongChecksum, wantStatus: http.StatusCreated, puts: 2, heads: 2},
		{name: "repair loses ETag race", lifecycle: LifecycleUploadFailed, initial: corrupted, headChecksum: wrongChecksum, repairStatus: http.StatusPreconditionFailed, wantStatus: http.StatusBadGateway, puts: 2, heads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const bucket = "private-assets"
			const tenant = "test-tenant"
			var mu sync.Mutex
			var puts, heads, gets int
			etag := "old-etag"
			store := NewMemoryStore()
			hash := hex.EncodeToString(digest[:])
			var existing FileAsset
			if tc.lifecycle != "" {
				var err error
				existing, err = store.CreatePending(t.Context(), CreateAssetInput{
					TenantID: tenant, OwnerType: "generic", OriginalName: "answer.pdf", ContentType: "application/pdf",
					SizeBytes: int64(len(content)), HashSHA256: hash, StorageBucket: bucket, StorageKey: "persisted.pdf",
				})
				if err != nil {
					t.Fatal(err)
				}
				switch tc.lifecycle {
				case LifecycleUploadFailed:
					existing, err = store.MarkUploadFailed(t.Context(), tenant, existing.ID, existing.Revision, "prior_failure")
				case LifecycleMissingObject:
					existing, err = store.Activate(t.Context(), tenant, existing.ID, existing.Revision)
					if err == nil {
						existing, err = store.MarkMissing(t.Context(), tenant, existing.ID, existing.Revision)
					}
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			storage := newTrustedUploadTestStorage(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Last-Modified", time.Unix(86400, 0).UTC().Format(http.TimeFormat))
				if r.Method == http.MethodGet && r.URL.Query().Has("location") {
					_, _ = io.WriteString(w, `<LocationConstraint>us-east-1</LocationConstraint>`)
					return
				}
				if existing.ID != "" && r.URL.Path != "/"+bucket+"/"+existing.StorageKey {
					t.Errorf("retry escaped the persisted object key: %s", r.URL.Path)
				}
				asset, found, err := store.FindDuplicate(t.Context(), tenant, "generic", "", hash)
				if err != nil || !found || asset.Lifecycle == LifecycleActive {
					t.Errorf("storage request preceded pending metadata or followed activation: %+v %v", asset, err)
				}
				w.Header().Set("ETag", `"`+etag+`"`)
				switch r.Method {
				case http.MethodPut:
					puts++
					uploaded, err := io.ReadAll(r.Body)
					if err != nil || !bytes.Equal(uploaded, content) || r.ContentLength != int64(len(content)) ||
						r.Header.Get("X-Amz-Content-Sha256") != hex.EncodeToString(digest[:]) ||
						r.Header.Get("X-Amz-Checksum-Sha256") != checksum || !strings.Contains(r.Header.Get("Authorization"), "x-amz-checksum-sha256") {
						t.Errorf("PUT body, length or signed digest mismatch: %q %v", uploaded, err)
					}
					if puts == 1 {
						if r.Header.Get("If-None-Match") != "*" {
							t.Error("new uploads must use conditional creation")
						}
						if tc.initial != nil {
							w.WriteHeader(http.StatusPreconditionFailed)
							_, _ = io.WriteString(w, `<Error><Code>PreconditionFailed</Code></Error>`)
							return
						}
					} else {
						if r.Header.Get("If-Match") != `"`+etag+`"` || r.Header.Get("If-None-Match") != "" {
							t.Error("repair must only replace the checked ETag")
						}
						if tc.repairStatus != 0 {
							w.WriteHeader(tc.repairStatus)
							_, _ = io.WriteString(w, `<Error><Code>PreconditionFailed</Code></Error>`)
							return
						}
					}
					etag = "new-etag"
					w.Header().Set("ETag", `"`+etag+`"`)
				case http.MethodHead:
					heads++
					if tc.checksumUnsupported && heads == 1 {
						w.WriteHeader(http.StatusNotImplemented)
						return
					}
					if tc.checksumUnsupported && r.Header.Get("X-Amz-Checksum-Mode") != "" {
						t.Error("fallback HEAD retained the unsupported checksum header")
					} else if !tc.checksumUnsupported && r.Header.Get("X-Amz-Checksum-Mode") != "ENABLED" {
						t.Error("HEAD did not request the native digest")
					}
					if etag == "new-etag" && r.Header.Get("If-Match") != `"`+etag+`"` {
						t.Error("HEAD did not pin the PUT receipt")
					}
					if tc.headStatus != 0 {
						w.WriteHeader(tc.headStatus)
						return
					}
					size := len(content) + tc.sizeDelta
					reported := tc.headChecksum
					if puts == 2 {
						reported = checksum
						size = len(content)
					}
					w.Header().Set("Content-Length", strconv.Itoa(size))
					w.Header().Set("X-Amz-Checksum-Sha256", reported)
					w.Header().Set("X-Amz-Checksum-Type", tc.checksumMode)
				case http.MethodGet:
					gets++
					if r.Header.Get("If-Match") != `"`+etag+`"` {
						t.Error("readback must verify the version observed by HEAD")
					}
					if tc.getStatus != 0 {
						w.WriteHeader(tc.getStatus)
						_, _ = io.WriteString(w, `<Error><Code>PreconditionFailed</Code></Error>`)
						return
					}
					w.Header().Set("Content-Length", strconv.Itoa(len(tc.readback)))
					_, _ = w.Write(tc.readback)
				default:
					t.Errorf("unexpected storage request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			}), "test-app-access", "test-app-secret")
			handler := NewHandler(store, storage, nil, config.FileConfig{Bucket: bucket})
			response := runMinIOTestUpload(t, handler, tenant, content)
			if response.Code != tc.wantStatus {
				t.Fatalf("HTTP status = %d, want %d: %s", response.Code, tc.wantStatus, response.Body)
			}
			asset, found, err := store.FindDuplicate(t.Context(), tenant, "generic", "", hash)
			wantLifecycle := LifecycleActive
			if tc.wantStatus != http.StatusCreated {
				wantLifecycle = LifecycleUploadFailed
				if tc.lifecycle == LifecycleMissingObject {
					wantLifecycle = LifecycleMissingObject
				}
			}
			if err != nil || !found || asset.Lifecycle != wantLifecycle {
				t.Fatalf("stored upload lifecycle = %q, want %q: %v", asset.Lifecycle, wantLifecycle, err)
			}
			if existing.ID != "" && (asset.ID != existing.ID || asset.StorageKey != existing.StorageKey) {
				t.Fatalf("retry changed asset identity or object key: before=%+v after=%+v", existing, asset)
			}
			if tc.wantStatus != http.StatusCreated && (tc.lifecycle == LifecycleUploadFailed || tc.lifecycle == LifecycleMissingObject) && (asset.Revision != existing.Revision || asset.LastError != existing.LastError) {
				t.Fatalf("failure rewrote an existing recovery state: before=%+v after=%+v", existing, asset)
			}
			mu.Lock()
			defer mu.Unlock()
			if puts != tc.puts || heads != tc.heads || gets != tc.gets {
				t.Fatalf("MinIO PUT=%d HEAD=%d GET=%d, want PUT=%d HEAD=%d GET=%d", puts, heads, gets, tc.puts, tc.heads, tc.gets)
			}
		})
	}
}

func TestMinIOUploadOverHTTPAlwaysReadsBackContent(t *testing.T) {
	// HTTP 响应中的摘要不能替代内容验证；伪造一个匹配摘要，但让存储返回同长度的错误字节。
	content := []byte("%PDF-1.4\nanswer\n")
	corrupted := bytes.Repeat([]byte{'x'}, len(content))
	digest := sha256.Sum256(content)
	var mu sync.Mutex
	var gets int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Last-Modified", time.Unix(86400, 0).UTC().Format(http.TimeFormat))
		w.Header().Set("ETag", `"untrusted-etag"`)
		if r.Method == http.MethodGet && r.URL.Query().Has("location") {
			_, _ = io.WriteString(w, `<LocationConstraint>us-east-1</LocationConstraint>`)
			return
		}
		switch r.Method {
		case http.MethodPut:
			if r.Header.Get("If-None-Match") != "" {
				t.Error("HTTP upload entered the TLS checksum fast path")
			}
			_, _ = io.Copy(io.Discard, r.Body)
		case http.MethodHead:
			if r.URL.Path != "/private-assets/" {
				w.Header().Set("Content-Length", strconv.Itoa(len(content)))
				w.Header().Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(digest[:]))
			}
		case http.MethodGet:
			gets++
			w.Header().Set("Content-Length", strconv.Itoa(len(content)))
			w.Header().Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(digest[:]))
			_, _ = w.Write(corrupted)
		default:
			t.Errorf("unexpected untrusted storage request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	storage, err := NewMinIOObjectStorage(config.MinIOConfig{
		Endpoint: strings.TrimPrefix(server.URL, "http://"), AccessKey: "test-app-access", SecretKey: "test-app-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryStore()
	handler := NewHandler(store, storage, nil, config.FileConfig{Bucket: "private-assets"})
	response := runMinIOTestUpload(t, handler, "test-tenant", content)
	if response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), "object_verification_failed") {
		t.Fatalf("HTTP checksum bypassed content verification: %d %s", response.Code, response.Body)
	}
	asset, found, err := store.FindDuplicate(t.Context(), "test-tenant", "generic", "", hex.EncodeToString(digest[:]))
	if err != nil || !found || asset.Lifecycle != LifecycleUploadFailed {
		t.Fatalf("untrusted upload was activated: %+v %v", asset, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if gets != 1 {
		t.Fatalf("HTTP content verification issued %d GETs, want 1", gets)
	}
}

func TestMinIOUploadReusesWinnerAfterConditionalRepairRace(t *testing.T) {
	// 第一个修复请求看到旧坏对象，随后被另一个请求抢先修复。旧 ETag 写入必须失败，下一次上传复用正确对象。
	content := []byte("%PDF-1.4\nraced upload\n")
	digest := sha256.Sum256(content)
	badDigest := sha256.Sum256(bytes.Repeat([]byte{'x'}, len(content)))
	input := CreateAssetInput{
		TenantID: "test-tenant", OwnerType: "generic", ContentType: "application/pdf", OriginalName: "answer.pdf",
		StorageBucket: "private-assets", StorageKey: "persisted.pdf", SizeBytes: int64(len(content)), HashSHA256: hex.EncodeToString(digest[:]),
	}
	store := NewMemoryStore()
	asset, err := store.CreatePending(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	asset, err = store.MarkUploadFailed(t.Context(), input.TenantID, asset.ID, asset.Revision, "prior_failure")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var puts, heads int
	winner := false
	storage := newTrustedUploadTestStorage(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodGet && r.URL.Query().Has("location") {
			_, _ = io.WriteString(w, `<LocationConstraint>us-east-1</LocationConstraint>`)
			return
		}
		if r.URL.Path != "/"+input.StorageBucket+"/"+input.StorageKey {
			t.Errorf("retry changed the persisted path: %s", r.URL)
		}
		switch r.Method {
		case http.MethodPut:
			puts++
			_, _ = io.Copy(io.Discard, r.Body)
			if puts == 2 {
				if r.Header.Get("If-Match") != `"old-etag"` || r.Header.Get("If-None-Match") != "" {
					t.Error("repair failed to compare the damaged version")
				}
				winner = true
			} else if r.Header.Get("If-None-Match") != "*" || r.Header.Get("If-Match") != "" {
				t.Error("retry can overwrite the winning object")
			}
			w.WriteHeader(http.StatusPreconditionFailed)
			_, _ = io.WriteString(w, `<Error><Code>PreconditionFailed</Code></Error>`)
		case http.MethodHead:
			heads++
			etag, checksum := "old-etag", base64.StdEncoding.EncodeToString(badDigest[:])
			if winner {
				etag, checksum = "winner-etag", base64.StdEncoding.EncodeToString(digest[:])
			}
			w.Header().Set("Last-Modified", time.Unix(86400, 0).UTC().Format(http.TimeFormat))
			w.Header().Set("ETag", `"`+etag+`"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(content)))
			w.Header().Set("X-Amz-Checksum-Sha256", checksum)
		default:
			t.Errorf("unexpected race recovery request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}), "test-app-access", "test-app-secret")
	handler := NewHandler(store, storage, nil, config.FileConfig{Bucket: input.StorageBucket})
	if response := runMinIOTestUpload(t, handler, input.TenantID, content); response.Code != http.StatusBadGateway {
		t.Fatalf("lost repair race should remain retryable: %d %s", response.Code, response.Body)
	}
	if response := runMinIOTestUpload(t, handler, input.TenantID, content); response.Code != http.StatusCreated {
		t.Fatalf("retry failed to reuse the winning upload: %d %s", response.Code, response.Body)
	}
	active, found, err := store.FindDuplicate(t.Context(), input.TenantID, "generic", "", input.HashSHA256)
	if err != nil || !found || active.ID != asset.ID || active.StorageKey != asset.StorageKey || active.Lifecycle != LifecycleActive {
		t.Fatalf("retry changed the persisted asset: %+v %v", active, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if puts != 3 || heads != 2 {
		t.Fatalf("unexpected race recovery work: PUT=%d HEAD=%d", puts, heads)
	}
}

func TestMinIOVerifiedUploadRejectsInvalidInputBeforeStorage(t *testing.T) {
	digest := sha256.Sum256([]byte("a"))
	valid := CreateAssetInput{SizeBytes: 1, HashSHA256: hex.EncodeToString(digest[:])}
	for _, tc := range []struct {
		name  string
		input CreateAssetInput
	}{
		{name: "invalid digest", input: CreateAssetInput{SizeBytes: 1, HashSHA256: strings.Repeat("g", 64)}},
		{name: "short digest", input: CreateAssetInput{SizeBytes: 1, HashSHA256: "abcd"}},
		{name: "empty file", input: CreateAssetInput{HashSHA256: valid.HashSHA256}},
		{name: "multipart size", input: CreateAssetInput{SizeBytes: maxSinglePutBytes + 1, HashSHA256: valid.HashSHA256}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 无客户端可调用，非法摘要和超出单次 PUT 的长度必须在发送前被拒绝。
			storage := &MinIOObjectStorage{}
			if err := storage.putVerifiedUpload(t.Context(), tc.input, strings.NewReader("a"), false); !errors.Is(err, ErrInvalidFile) {
				t.Fatalf("expected invalid input error, got %v", err)
			}
		})
	}
}

func TestMinIOVerifiedUploadDoesNotRecoverUnrelatedCreationFailures(t *testing.T) {
	content := []byte("answer")
	digest := sha256.Sum256(content)
	input := CreateAssetInput{
		StorageBucket: "private-assets", StorageKey: "answer.pdf", SizeBytes: int64(len(content)),
		HashSHA256: hex.EncodeToString(digest[:]), ContentType: "application/pdf",
	}
	for _, code := range []string{"PreconditionFailed", "NoSuchBucket"} {
		t.Run(code, func(t *testing.T) {
			var mu sync.Mutex
			var puts int
			storage := newTrustedUploadTestStorage(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method == http.MethodGet && r.URL.Query().Has("location") {
					_, _ = io.WriteString(w, `<LocationConstraint>us-east-1</LocationConstraint>`)
					return
				}
				if r.Method != http.MethodPut || r.Header.Get("If-None-Match") != "*" {
					t.Errorf("creation failure caused an unexpected storage request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				puts++
				_, _ = io.Copy(io.Discard, r.Body)
				status := http.StatusPreconditionFailed
				if code == "NoSuchBucket" {
					status = http.StatusNotFound
				}
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `<Error><Code>`+code+`</Code></Error>`)
			}), "test-app-access", "test-app-secret")
			err := storage.putVerifiedUpload(t.Context(), input, bytes.NewReader(content), false)
			if minio.ToErrorResponse(err).Code != code && !(code == "NoSuchBucket" && errors.Is(err, ErrBucketMissing)) {
				t.Fatalf("unexpected creation failure: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if puts != 1 {
				t.Fatalf("creation failure caused %d PUTs, want 1", puts)
			}
		})
	}
}

func newTrustedUploadTestStorage(t *testing.T, upstream http.Handler, accessKey, secretKey string) *MinIOObjectStorage {
	t.Helper()
	server := httptest.NewTLSServer(upstream)
	t.Cleanup(server.Close)
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(caFile, ca, 0600); err != nil {
		t.Fatal(err)
	}
	storage, err := NewMinIOObjectStorage(config.MinIOConfig{
		Endpoint: strings.TrimPrefix(server.URL, "https://"), AccessKey: accessKey, SecretKey: secretKey,
		UseSSL: true, TLSCAFile: caFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	return storage
}

func runMinIOTestUpload(t *testing.T, handler *Handler, tenant string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	body := &bytes.Buffer{}
	form := multipart.NewWriter(body)
	file, err := form.CreateFormFile("file", "answer.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/files", body)
	request.Header.Set("Content-Type", form.FormDataContentType())
	ctx := auth.WithUser(t.Context(), auth.User{ID: "test-user", TenantID: tenant})
	response := httptest.NewRecorder()
	handler.Upload(response, request.WithContext(auth.WithAccessScope(ctx, auth.AccessScope{TenantID: tenant, TenantWide: true})))
	return response
}

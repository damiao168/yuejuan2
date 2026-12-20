package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
)

func TestMinIOVerifiedUploadDisposableTLSServer(t *testing.T) {
	cfg := disposableTLSMinIOConfig(t)
	storage, err := NewMinIOObjectStorage(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	bucket := "verified-upload-test-" + uuid.NewString()
	if err := storage.client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		storage.client.TraceOff()
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		for object := range storage.client.ListObjects(cleanup, bucket, minio.ListObjectsOptions{Recursive: true}) {
			if object.Err != nil {
				t.Errorf("list disposable objects for cleanup: %v", object.Err)
				break
			}
			if err := storage.Remove(cleanup, bucket, object.Key); err != nil {
				t.Errorf("cleanup disposable object: %v", err)
			}
		}
		if err := storage.client.RemoveBucket(cleanup, bucket); err != nil {
			t.Errorf("cleanup disposable bucket: %v", err)
		}
	})
	trace := &nativeUploadTrace{}
	storage.client.TraceOn(trace)

	t.Run("private CA is required", func(t *testing.T) {
		untrustedCfg := cfg
		untrustedCfg.TLSCAFile = ""
		untrusted, err := NewMinIOObjectStorage(untrustedCfg)
		if err != nil {
			t.Fatal(err)
		}
		_, err = untrusted.client.BucketExists(ctx, bucket)
		var unknownCA x509.UnknownAuthorityError
		if !errors.As(err, &unknownCA) {
			t.Fatalf("untrusted native server must fail certificate verification: %v", err)
		}
	})

	t.Run("worker ticket grants private GET for only the signed file", func(t *testing.T) {
		const key = "authorized.pdf"
		content := []byte("%PDF-1.4\nworker download ticket\n")
		for _, object := range []string{key, "different.pdf"} {
			if _, err := storage.client.PutObject(ctx, bucket, object, bytes.NewReader(content), int64(len(content)),
				minio.PutObjectOptions{ContentType: "application/pdf"}); err != nil {
				t.Fatal(err)
			}
		}
		deadline := time.Now().Add(30 * time.Second)
		signed, expires, err := storage.PresignDownload(ctx, bucket, key, deadline)
		if err != nil || !expires.After(time.Now()) || expires.After(deadline) {
			t.Fatalf("invalid worker ticket window: expiry=%v error=%v", expires, err)
		}
		privateCA, err := os.ReadFile(cfg.TLSCAFile)
		if err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(privateCA) {
			t.Fatal("native fixture CA is invalid")
		}
		receiver := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
		defer receiver.CloseIdleConnections()
		client := &http.Client{Transport: receiver, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}}
		send := func(method, target string, want int) *http.Response {
			t.Helper()
			// 直读带票据即可，不附带网关认证或任务能力头。测试输出不打印签名 URL。
			request, err := http.NewRequestWithContext(ctx, method, target, nil)
			if err != nil {
				t.Fatal("could not construct private test request")
			}
			result, err := client.Do(request)
			if err != nil {
				t.Fatal("could not send private test request")
			}
			t.Cleanup(func() { _ = result.Body.Close() })
			if result.StatusCode != want {
				t.Fatalf("private MinIO returned %d, want %d", result.StatusCode, want)
			}
			return result
		}
		download := send(http.MethodGet, signed, http.StatusOK)
		actual, err := io.ReadAll(download.Body)
		if err != nil || !bytes.Equal(actual, content) || download.ContentLength != int64(len(content)) ||
			download.Header.Get("Cache-Control") != workerFileCacheControl {
			t.Fatalf("private download did not match the original bytes and headers: %v", err)
		}
		changed, err := url.Parse(signed)
		if err != nil {
			t.Fatal("ticket is not a valid URL")
		}
		changed.Path = strings.TrimSuffix(changed.Path, key) + "different.pdf"
		send(http.MethodGet, changed.String(), http.StatusForbidden)
		send(http.MethodHead, signed, http.StatusForbidden)
		changed.RawQuery = ""
		send(http.MethodGet, changed.String(), http.StatusForbidden)
	})

	t.Run("worker PUT binds length checksum and first write", func(t *testing.T) {
		// 在真实 MinIO 上验证存储端约束。网关提交只需要原生整件摘要，不能依赖 Worker 自报。
		const key = "worker-output.pdf"
		content := []byte("%PDF-1.4\nprivate normalized output\n")
		digest := sha256.Sum256(content)
		checksum := base64.StdEncoding.EncodeToString(digest[:])
		asset := FileAsset{StorageBucket: bucket, StorageKey: key, ContentType: "application/pdf",
			HashSHA256: hex.EncodeToString(digest[:]), SizeBytes: int64(len(content))}
		deadline := time.Now().Add(30 * time.Second)
		ticket, err := storage.PresignWorkerUpload(ctx, asset, deadline)
		if err != nil {
			t.Fatal("could not sign disposable upload")
		}
		upload, err := url.Parse(ticket.URL)
		if err != nil || !ticket.ExpiresAt.After(time.Now()) || ticket.ExpiresAt.After(deadline) {
			t.Fatal("signed direct upload has an invalid URL or expiry")
		}
		headers := make(http.Header, len(ticket.Headers))
		for name, value := range ticket.Headers {
			headers.Set(name, value)
		}
		signedHeaders := strings.Split(upload.Query().Get("X-Amz-SignedHeaders"), ";")
		for _, header := range []string{"content-length", "content-type", "if-none-match", "x-amz-checksum-sha256"} {
			if !slices.Contains(signedHeaders, header) {
				t.Errorf("upload signature omitted %q", header)
			}
		}
		certificate, err := os.ReadFile(cfg.TLSCAFile)
		if err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(certificate) {
			t.Fatal("native fixture CA is invalid")
		}
		transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}}
		send := func(label, path string, body []byte, requestHeaders http.Header, want int) {
			t.Helper()
			target := *upload
			target.Path = path
			request, err := http.NewRequestWithContext(ctx, http.MethodPut, target.String(), bytes.NewReader(body))
			if err != nil {
				t.Fatalf("%s: could not construct the direct upload", label)
			}
			request.Header = requestHeaders.Clone()
			// net/http sends the actual Content-Length from the body reader.
			request.Header.Del("Content-Length")
			response, err := client.Do(request)
			if err != nil {
				t.Fatalf("%s: could not send the direct upload", label)
			}
			defer response.Body.Close()
			var failure struct{ Code string }
			if response.StatusCode >= 400 {
				if err := xml.NewDecoder(io.LimitReader(response.Body, 16<<10)).Decode(&failure); err != nil || failure.Code == "" {
					t.Fatalf("%s: private MinIO returned %d without an S3 error code", label, response.StatusCode)
				}
				t.Logf("%s: HTTP %d, S3 %s", label, response.StatusCode, failure.Code)
			}
			if response.StatusCode != want {
				t.Fatalf("%s: private MinIO returned %d (%s), want %d", label, response.StatusCode, failure.Code, want)
			}
		}
		other := strings.TrimSuffix(upload.Path, key) + "different.pdf"
		send("wrong key", other, content, headers, http.StatusForbidden)
		send("wrong size", upload.Path, content[:len(content)-1], headers, http.StatusForbidden)
		withoutCondition := headers.Clone()
		withoutCondition.Del("If-None-Match")
		send("overwrite condition removed", upload.Path, content, withoutCondition, http.StatusBadRequest)
		changed := bytes.Clone(content)
		changed[len(changed)-1] ^= 1
		send("wrong bytes with the signed checksum", upload.Path, changed, headers, http.StatusBadRequest)
		send("authorized first upload", upload.Path, content, headers, http.StatusOK)
		send("replay cannot overwrite the object", upload.Path, content, headers, http.StatusPreconditionFailed)

		trace.reset()
		ok, err := storage.VerifyWorkerUpload(ctx, asset)
		if err != nil || !ok {
			t.Fatalf("native SHA-256 did not confirm the direct upload: %v", err)
		}
		trace.assertObjectRequests(t, bucket, key, 0, 1, 0, checksum)
	})

	t.Run("handler activates with native SHA256 and HEAD only", func(t *testing.T) {
		content := []byte("%PDF-1.4\nnative fresh upload\n")
		digest := sha256.Sum256(content)
		store := NewMemoryStore()
		handler := NewHandler(store, storage, nil, config.FileConfig{Bucket: bucket})
		trace.reset()
		response := runMinIOTestUpload(t, handler, "native-test-tenant", content)
		if response.Code != http.StatusCreated {
			t.Fatalf("native handler upload: %d %s", response.Code, response.Body)
		}
		asset, found, err := store.FindDuplicate(ctx, "native-test-tenant", "generic", "", hex.EncodeToString(digest[:]))
		if err != nil || !found || asset.Lifecycle != LifecycleActive {
			t.Fatalf("native upload did not activate: %+v %v", asset, err)
		}
		trace.assertObjectRequests(t, bucket, asset.StorageKey, 1, 1, 0, base64.StdEncoding.EncodeToString(digest[:]))

		// 采集完成重试共用这一校验入口。已有完整对象只查摘要，缺对象才允许回到上传。
		trace.reset()
		matches, err := storage.VerifyExistingUpload(ctx, asset)
		if err != nil || !matches {
			t.Fatalf("existing native object did not match: %v, %v", matches, err)
		}
		trace.assertObjectRequests(t, bucket, asset.StorageKey, 0, 1, 0, base64.StdEncoding.EncodeToString(digest[:]))
		asset.StorageKey = "missing-for-retry.pdf"
		if matches, err := storage.VerifyExistingUpload(ctx, asset); err != nil || matches {
			t.Fatalf("missing native object should allow upload: %v, %v", matches, err)
		}
	})

	t.Run("native server rejects mismatched signed digest", func(t *testing.T) {
		content := []byte("actual uploaded bytes")
		wrong := sha256.Sum256([]byte("different bytes"))
		input := CreateAssetInput{
			StorageBucket: bucket, StorageKey: "invalid-digest.pdf", ContentType: "application/pdf",
			SizeBytes: int64(len(content)), HashSHA256: hex.EncodeToString(wrong[:]),
		}
		trace.reset()
		err := storage.putVerifiedUpload(ctx, input, bytes.NewReader(content), false)
		response := minio.ToErrorResponse(err)
		if err == nil || (response.Code != "XAmzContentSHA256Mismatch" && response.Code != "BadDigest") {
			t.Fatalf("native MinIO did not reject the mismatched digest: %v", err)
		}
		trace.assertObjectRequests(t, bucket, input.StorageKey, 1, 0, 0, "")
		if _, err := storage.Stat(ctx, bucket, input.StorageKey); !errors.Is(err, ErrObjectNotFound) {
			t.Fatalf("rejected payload left a readable object: %v", err)
		}
	})

	for _, tc := range []struct {
		name              string
		failed, damaged   bool
		nativeChecksum    bool
		puts, heads, gets int
	}{
		{name: "pending reuses native checksum", nativeChecksum: true, puts: 1, heads: 1},
		{name: "failed reuses native checksum", failed: true, nativeChecksum: true, puts: 1, heads: 1},
		{name: "legacy object is read back", puts: 1, heads: 1, gets: 1},
		{name: "failed damaged object is conditionally repaired", failed: true, damaged: true, puts: 2, heads: 2, gets: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := []byte("%PDF-1.4\nnative recovery " + tc.name + "\n")
			digest := sha256.Sum256(content)
			input := CreateAssetInput{
				TenantID: "native-test-tenant", OwnerType: "generic", OriginalName: "answer.pdf", ContentType: "application/pdf",
				StorageBucket: bucket, StorageKey: "recovery-" + uuid.NewString() + ".pdf",
				SizeBytes: int64(len(content)), HashSHA256: hex.EncodeToString(digest[:]),
			}
			store := NewMemoryStore()
			pending, err := store.CreatePending(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			if tc.failed {
				pending, err = store.MarkUploadFailed(ctx, input.TenantID, pending.ID, pending.Revision, "synthetic_previous_failure")
				if err != nil {
					t.Fatal(err)
				}
			}
			seed := content
			if tc.damaged {
				seed = bytes.Repeat([]byte{'x'}, len(content))
			}
			opts := minio.PutObjectOptions{ContentType: input.ContentType, DisableContentSha256: true}
			if tc.nativeChecksum {
				opts.UserMetadata = map[string]string{minio.ChecksumSHA256.Key(): base64.StdEncoding.EncodeToString(digest[:])}
			}
			core := minio.Core{Client: storage.client}
			if _, err := core.PutObject(ctx, bucket, input.StorageKey, bytes.NewReader(seed), int64(len(seed)), "", "", opts); err != nil {
				t.Fatal(err)
			}
			handler := NewHandler(store, storage, nil, config.FileConfig{Bucket: bucket})
			trace.reset()
			response := runMinIOTestUpload(t, handler, input.TenantID, content)
			if response.Code != http.StatusCreated {
				t.Fatalf("native recovery upload: %d %s", response.Code, response.Body)
			}
			active, found, err := store.FindDuplicate(ctx, input.TenantID, "generic", "", input.HashSHA256)
			if err != nil || !found || active.ID != pending.ID || active.StorageKey != pending.StorageKey || active.Lifecycle != LifecycleActive {
				t.Fatalf("native recovery changed the persisted asset: %+v %v", active, err)
			}
			checksum := ""
			if tc.nativeChecksum || tc.damaged {
				checksum = base64.StdEncoding.EncodeToString(digest[:])
			}
			trace.assertObjectRequests(t, bucket, input.StorageKey, tc.puts, tc.heads, tc.gets, checksum)
		})
	}
}

type nativeUploadObservation struct {
	method, path, checksum string
	status                 int
}

type nativeUploadTrace struct {
	mu           sync.Mutex
	current      nativeUploadObservation
	observations []nativeUploadObservation
}

// 只保留请求方法、路径、状态和对象校验和；丢弃原始 trace，避免把签名凭据写入日志。
// SDK 的公开 trace 不替换生产 TLS transport，因此仍验证同一 CA 和服务端证书。
func (trace *nativeUploadTrace) Write(data []byte) (int, error) {
	trace.mu.Lock()
	defer trace.mu.Unlock()
	lines := strings.Split(string(data), "\r\n")
	fields := strings.Fields(lines[0])
	if len(fields) >= 3 && strings.HasPrefix(fields[2], "HTTP/") {
		if target, err := url.ParseRequestURI(fields[1]); err == nil && target.RawQuery == "" {
			trace.current = nativeUploadObservation{method: fields[0], path: target.Path}
		} else {
			trace.current = nativeUploadObservation{}
		}
	} else if len(fields) >= 2 && strings.HasPrefix(fields[0], "HTTP/") && trace.current.method != "" {
		trace.current.status, _ = strconv.Atoi(fields[1])
		for _, line := range lines[1:] {
			key, value, found := strings.Cut(line, ":")
			if found && strings.EqualFold(key, minio.ChecksumSHA256.Key()) {
				trace.current.checksum = strings.TrimSpace(value)
			}
		}
		trace.observations = append(trace.observations, trace.current)
		trace.current = nativeUploadObservation{}
	}
	return len(data), nil
}

func (trace *nativeUploadTrace) reset() {
	trace.mu.Lock()
	defer trace.mu.Unlock()
	trace.current = nativeUploadObservation{}
	trace.observations = nil
}

func (trace *nativeUploadTrace) assertObjectRequests(t *testing.T, bucket, key string, puts, heads, gets int, checksum string) {
	t.Helper()
	trace.mu.Lock()
	defer trace.mu.Unlock()
	counts := map[string]int{}
	var lastHead nativeUploadObservation
	for _, observed := range trace.observations {
		if observed.path != "/"+bucket+"/"+key {
			continue
		}
		counts[observed.method]++
		if observed.method == http.MethodHead {
			lastHead = observed
		}
	}
	if counts[http.MethodPut] != puts || counts[http.MethodHead] != heads || counts[http.MethodGet] != gets {
		t.Fatalf("native object requests = %v, want PUT=%d HEAD=%d GET=%d", counts, puts, heads, gets)
	}
	if checksum != "" && (lastHead.status != http.StatusOK || lastHead.checksum != checksum) {
		t.Fatalf("native HEAD did not return the complete SHA256: %+v", lastHead)
	}
}

func disposableTLSMinIOConfig(t *testing.T) config.MinIOConfig {
	t.Helper()
	endpoint := os.Getenv("EDUGRADE_TEST_MINIO_TLS_ENDPOINT")
	if endpoint == "" {
		t.Skip("EDUGRADE_TEST_MINIO_TLS_ENDPOINT is not set")
	}
	// 此测试会创建和删除独立桶，只接受数字回环地址。CA 只交给本客户端，不导入系统证书库。
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("EDUGRADE_TEST_MINIO_TLS_ENDPOINT must be a loopback IP address and port")
	}
	cfg := config.MinIOConfig{
		Endpoint: endpoint, UseSSL: true,
		AccessKey: os.Getenv("EDUGRADE_TEST_MINIO_ACCESS_KEY"), SecretKey: os.Getenv("EDUGRADE_TEST_MINIO_SECRET_KEY"),
		TLSCAFile: os.Getenv("EDUGRADE_TEST_MINIO_TLS_CA_FILE"),
	}
	if cfg.AccessKey == "" || cfg.SecretKey == "" || cfg.TLSCAFile == "" {
		t.Fatal("disposable MinIO credentials and a private TLS CA file are required")
	}
	return cfg
}

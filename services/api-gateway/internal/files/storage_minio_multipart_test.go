package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
)

const multipartTestBucket = "private-scans"
const multipartTestKey = "tenant/tenant-1/files/answer.pdf"
const multipartTestUploadID = "test+/="

func TestMinIONativeMultipartSignsPartsAndConditionallyCompletes(t *testing.T) {
	chunks := [][]byte{bytes.Repeat([]byte{'x'}, minMultipartPartBytes), []byte("final part")}
	digests := [][sha256.Size]byte{sha256.Sum256(chunks[0]), sha256.Sum256(chunks[1])}
	storage := newMultipartTestStorage(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		switch {
		case r.Method == http.MethodPost && query.Has("uploads"):
			if r.Header.Get("Content-Type") != "application/pdf" || r.Header.Get("X-Amz-Checksum-Algorithm") != "SHA256" || r.Header.Get("X-Amz-Checksum-Type") != "COMPOSITE" || r.Header.Get("X-Amz-Acl") != "" {
				t.Errorf("unexpected initiation headers: %v", r.Header)
			}
			_, _ = fmt.Fprintf(w, `<InitiateMultipartUploadResult><UploadId>%s</UploadId></InitiateMultipartUploadResult>`, multipartTestUploadID)
		case r.Method == http.MethodPut && query.Get("uploadId") == multipartTestUploadID:
			number, err := strconv.Atoi(query.Get("partNumber"))
			if err != nil || number < 1 || number > len(chunks) {
				t.Errorf("unexpected part number %q", query.Get("partNumber"))
				http.Error(w, "bad part", http.StatusBadRequest)
				return
			}
			checksum := base64.StdEncoding.EncodeToString(digests[number-1][:])
			digest := sha256.New()
			size, err := io.Copy(digest, r.Body)
			if err != nil || size != int64(len(chunks[number-1])) || r.ContentLength != size || !bytes.Equal(digest.Sum(nil), digests[number-1][:]) {
				t.Errorf("incorrect streamed part: size=%d Content-Length=%d err=%v", size, r.ContentLength, err)
			}
			if r.Header.Get("X-Amz-Content-Sha256") != hex.EncodeToString(digests[number-1][:]) || r.Header.Get("X-Amz-Checksum-Sha256") != checksum || !strings.Contains(r.Header.Get("Authorization"), "x-amz-checksum-sha256") {
				t.Errorf("multipart digest was not bound to the signed request: %v", r.Header)
			}
			w.Header().Set("ETag", fmt.Sprintf(`"etag-%d"`, number))
			w.Header().Set("X-Amz-Checksum-Sha256", checksum)
		case r.Method == http.MethodPost && query.Get("uploadId") == multipartTestUploadID:
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("complete can overwrite an existing object")
			}
			var request struct {
				Parts []struct {
					Number         int    `xml:"PartNumber"`
					ETag           string `xml:"ETag"`
					ChecksumSHA256 string `xml:"ChecksumSHA256"`
				} `xml:"Part"`
			}
			if err := xml.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Parts) != len(chunks) {
				t.Errorf("incorrect completion manifest: %+v %v", request, err)
			} else {
				for i, part := range request.Parts {
					if part.Number != i+1 || part.ETag != fmt.Sprintf("etag-%d", i+1) || part.ChecksumSHA256 != base64.StdEncoding.EncodeToString(digests[i][:]) {
						t.Errorf("incorrect completed part: %+v", part)
					}
				}
			}
			w.Header().Set("X-Amz-Version-Id", "version-1")
			_, _ = fmt.Fprintf(w, `<CompleteMultipartUploadResult><Bucket>%s</Bucket><Key>%s</Key><ETag>"complete-tag"</ETag></CompleteMultipartUploadResult>`, multipartTestBucket, multipartTestKey)
		default:
			t.Errorf("unexpected multipart request: %s %s", r.Method, r.URL)
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
	}))
	upload, err := storage.BeginMultipart(t.Context(), multipartTestBucket, multipartTestKey, "application/pdf")
	if err != nil || upload != (MultipartUploadRef{Bucket: multipartTestBucket, Key: multipartTestKey, ID: multipartTestUploadID}) {
		t.Fatalf("begin: %+v %v", upload, err)
	}
	parts := make([]MultipartPartReceipt, 0, len(chunks))
	var total int64
	for i, data := range chunks {
		size := int64(len(data))
		body := bytes.NewReader(append([]byte{'!'}, data...))
		if _, err := body.Seek(1, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		part, err := storage.PutMultipartPart(t.Context(), upload, i+1, body, size, hex.EncodeToString(digests[i][:]))
		if err != nil {
			t.Fatalf("put part %d: %v", i+1, err)
		}
		parts = append(parts, part)
		total += size
	}
	commit, err := storage.CompleteMultipart(t.Context(), upload, total, parts)
	if err != nil || commit != (MultipartCommit{ETag: "complete-tag", VersionID: "version-1"}) {
		t.Fatalf("complete: %+v %v", commit, err)
	}
}

func TestMinIONativeMultipartRejectsUnexpectedReceiptsAndHandlesRetries(t *testing.T) {
	storage := newMultipartTestStorage(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("uploadId") != multipartTestUploadID {
			t.Errorf("unexpected upload ID: %s", r.URL)
			http.Error(w, "bad upload ID", http.StatusBadRequest)
			return
		}
		switch r.Method {
		case http.MethodPut:
			w.Header().Set("ETag", `"unverified-part"`)
			w.Header().Set("X-Amz-Checksum-Sha256", "wrong-checksum")
		case http.MethodPost:
			w.WriteHeader(http.StatusPreconditionFailed)
			_, _ = io.WriteString(w, `<Error><Code>PreconditionFailed</Code></Error>`)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `<Error><Code>NoSuchUpload</Code></Error>`)
		default:
			t.Errorf("unexpected multipart request: %s %s", r.Method, r.URL)
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
	}))
	upload := MultipartUploadRef{Bucket: multipartTestBucket, Key: multipartTestKey, ID: multipartTestUploadID}
	data := []byte("tiny final part")
	digest := sha256.Sum256(data)
	size := int64(len(data))
	hash := hex.EncodeToString(digest[:])
	if receipt, err := storage.PutMultipartPart(t.Context(), upload, 1, bytes.NewReader(data), size, hash); err == nil || receipt != (MultipartPartReceipt{}) {
		t.Fatalf("accepted unverified part receipt: %+v %v", receipt, err)
	}
	parts := []MultipartPartReceipt{{Number: 1, SizeBytes: size, ETag: "etag-1", SHA256: hash}}
	if _, err := storage.CompleteMultipart(t.Context(), upload, size, parts); !errors.Is(err, ErrMultipartTargetExists) {
		t.Fatalf("known target should fail conditional complete: %v", err)
	}
	if err := storage.AbortMultipart(t.Context(), upload); err != nil {
		t.Fatalf("already absent upload should allow abort retry: %v", err)
	}
}

func TestMinIONativeMultipartRejectsInvalidManifestsBeforeStorage(t *testing.T) {
	// 无客户端可调用，防止格式错误直接进入对象存储操作。
	storage := &MinIOObjectStorage{}
	upload := MultipartUploadRef{Bucket: multipartTestBucket, Key: multipartTestKey, ID: multipartTestUploadID}
	part := MultipartPartReceipt{Number: 1, SizeBytes: 4 * 1024 * 1024, ETag: "etag-1", SHA256: strings.Repeat("a", 64)}
	last := MultipartPartReceipt{Number: 2, SizeBytes: 3, ETag: "etag-2", SHA256: strings.Repeat("b", 64)}
	if _, err := storage.CompleteMultipart(t.Context(), upload, part.SizeBytes+last.SizeBytes, []MultipartPartReceipt{part, last}); err == nil {
		t.Fatal("accepted a 4 MiB non-final part")
	}
	if _, err := storage.CompleteMultipart(t.Context(), upload, last.SizeBytes, []MultipartPartReceipt{last}); err == nil {
		t.Fatal("accepted a manifest without the first part")
	}
	if _, err := storage.CompleteMultipart(t.Context(), upload, part.SizeBytes+1, []MultipartPartReceipt{part}); err == nil {
		t.Fatal("accepted a manifest with the wrong total size")
	}
	if _, err := storage.PutMultipartPart(t.Context(), upload, 1, strings.NewReader("a"), 1, "invalid"); err == nil {
		t.Fatal("accepted a non-SHA-256 part digest")
	}
}

func TestMinIONativeMultipartDisposableServer(t *testing.T) {
	// CI 复用同一台临时 TLS 实例，每个用例仍有独立桶。仅旧的本地夹具使用明文回环地址。
	var cfg config.MinIOConfig
	if os.Getenv("EDUGRADE_TEST_MINIO_TLS_ENDPOINT") != "" {
		cfg = disposableTLSMinIOConfig(t)
	} else {
		endpoint := os.Getenv("EDUGRADE_TEST_MINIO_ENDPOINT")
		if endpoint == "" {
			t.Skip("EDUGRADE_TEST_MINIO_ENDPOINT is not set")
		}
		// 集成测试会创建和删除桶。仅允许临时实例的回环地址，并为每次运行生成独立桶名。
		host, _, err := net.SplitHostPort(endpoint)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			t.Fatal("EDUGRADE_TEST_MINIO_ENDPOINT must be a loopback IP address and port")
		}
		accessKey := os.Getenv("EDUGRADE_TEST_MINIO_ACCESS_KEY")
		secretKey := os.Getenv("EDUGRADE_TEST_MINIO_SECRET_KEY")
		if accessKey == "" || secretKey == "" {
			t.Fatal("disposable MinIO credentials are required")
		}
		cfg = config.MinIOConfig{Endpoint: endpoint, AccessKey: accessKey, SecretKey: secretKey}
	}
	storage, err := NewMinIOObjectStorage(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	bucket := "multipart-test-" + uuid.NewString()
	if err := storage.client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
		t.Fatal(err)
	}
	var uploads []MultipartUploadRef
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		for _, upload := range uploads {
			if err := storage.AbortMultipart(cleanup, upload); err != nil {
				t.Errorf("cleanup multipart upload: %v", err)
			}
		}
		if err := storage.Remove(cleanup, bucket, multipartTestKey); err != nil {
			t.Errorf("cleanup completed object: %v", err)
		}
		if err := storage.client.RemoveBucket(cleanup, bucket); err != nil {
			t.Errorf("cleanup test bucket: %v", err)
		}
	})

	writeParts := func(parts ...[]byte) (MultipartUploadRef, int64, []MultipartPartReceipt) {
		t.Helper()
		upload, err := storage.BeginMultipart(ctx, bucket, multipartTestKey, "application/pdf")
		if err != nil {
			t.Fatal(err)
		}
		uploads = append(uploads, upload)
		var total int64
		receipts := make([]MultipartPartReceipt, 0, len(parts))
		for i, part := range parts {
			size := int64(len(part))
			digest := sha256.Sum256(part)
			receipt, err := storage.PutMultipartPart(ctx, upload, i+1, bytes.NewReader(part), size, hex.EncodeToString(digest[:]))
			if err != nil {
				t.Fatalf("upload part %d: %v", i+1, err)
			}
			total += size
			receipts = append(receipts, receipt)
		}
		return upload, total, receipts
	}
	data := bytes.Repeat([]byte{'a'}, minMultipartPartBytes)
	tail := []byte("short final part")
	upload, size, parts := writeParts(data, tail)
	if _, err := storage.Stat(ctx, bucket, multipartTestKey); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("uncommitted parts exposed an object: %v", err)
	}
	if commit, err := storage.CompleteMultipart(ctx, upload, size, parts); err != nil || commit.ETag == "" {
		t.Fatalf("complete multipart object: %+v %v", commit, err)
	}
	second, secondSize, secondParts := writeParts([]byte("must not replace this object"))
	if _, err := storage.CompleteMultipart(ctx, second, secondSize, secondParts); !errors.Is(err, ErrMultipartTargetExists) {
		t.Fatalf("expected a conditional write failure for the existing object: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := storage.AbortMultipart(ctx, second); err != nil {
			t.Fatalf("abort attempt %d: %v", i+1, err)
		}
	}
	object, err := storage.Get(ctx, bucket, multipartTestKey)
	if err != nil {
		t.Fatal(err)
	}
	defer object.Close()
	actual := sha256.New()
	readSize, err := io.Copy(actual, object)
	expected := sha256.Sum256(append(data, tail...))
	if err != nil || readSize != size || !bytes.Equal(actual.Sum(nil), expected[:]) {
		t.Fatalf("readback differs from the uploaded original: size=%d err=%v", readSize, err)
	}
}

func newMultipartTestStorage(t *testing.T, handler http.Handler) *MinIOObjectStorage {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		if r.Method == http.MethodGet && r.URL.Path == "/"+multipartTestBucket+"/" && r.URL.Query().Has("location") {
			_, _ = io.WriteString(w, `<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`)
			return
		}
		if r.URL.Path != "/"+multipartTestBucket+"/"+multipartTestKey {
			t.Errorf("multipart operation escaped its destination: %s %s", r.Method, r.URL)
			http.Error(w, "bad path", http.StatusBadRequest)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	storage, err := NewMinIOObjectStorage(config.MinIOConfig{
		Endpoint:  strings.TrimPrefix(server.URL, "http://"),
		AccessKey: "test-app-access",
		SecretKey: "test-app-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	return storage
}

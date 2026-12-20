package files

import (
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

func TestMinIOPresignDownloadBindsObjectAndDeadline(t *testing.T) {
	client, err := minio.New("minio.internal:9000", &minio.Options{
		Creds: credentials.NewStaticV4("test-key", "test-secret", ""), Secure: true, Region: "us-east-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	storage := &MinIOObjectStorage{client: client, trustedResponse: true}
	deadline := time.Now().Add(31 * time.Second)
	signed, expires, err := storage.PresignDownload(t.Context(), "private-fixture", "tenant-1/scans/answer #1.pdf", deadline)
	if err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse(signed)
	if err != nil {
		t.Fatal(err)
	}
	if target.Scheme != "https" || target.Host != "minio.internal:9000" ||
		target.Path != "/private-fixture/tenant-1/scans/answer #1.pdf" || target.User != nil || target.Fragment != "" {
		t.Fatalf("signed target changed the configured endpoint or object: %s %s %s", target.Scheme, target.Host, target.Path)
	}
	query := target.Query()
	if query.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" || query.Get("X-Amz-Signature") == "" ||
		query.Get("response-cache-control") != workerFileCacheControl || expires.After(deadline) ||
		expires.Before(deadline.Add(-2*time.Second)) {
		t.Fatal("signed download does not enforce the expected expiration and cache policy")
	}
	if _, _, err := storage.PresignDownload(t.Context(), "private-fixture", "answer.pdf", time.Now().Add(-time.Second)); !errors.Is(err, errDownloadTicketUnavailable) {
		t.Fatalf("expired deadline returned %v", err)
	}

	storage.trustedResponse = false
	if _, _, err := storage.PresignDownload(t.Context(), "private-fixture", "answer.pdf", deadline); !errors.Is(err, errDownloadTicketUnavailable) {
		t.Fatalf("untrusted endpoint returned %v", err)
	}
}

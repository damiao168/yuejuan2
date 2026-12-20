package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/exportjob"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/minioadapter"
	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
)

func TestPostgresAsyncAuditExportThroughAuthenticatedRoutes(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for asynchronous audit export verification")
	}
	database := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, database)
	e2eActivatePostgresDemoUsers(t, database, []string{"tenant_admin", "auditor"})
	actorID := e2eLookupUserID(t, database, "demo", "tenant_admin")
	objects, bucket := e2ePrivateExportObjectStorage(t)
	router := e2ePostgresRouterWithBucket(database, objects, bucket)
	admin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	otherActor := e2eLoginWithTenant(t, router, "demo", "auditor", "ChangeMe123!")

	const rowCount = 20_000
	const action = "synthetic.export.job"
	// 同批审计记录共享时间戳，真实 PostgreSQL 游标须使用 ID 决胜，避免分页漏行。
	bookmarkExec(t, database, `INSERT INTO audit_log(tenant_id,actor_id,action,target_type,before_value,after_value,reason)
SELECT u.tenant_id,u.id,$2,'audit_log',
  jsonb_build_object('snapshot',repeat('a',350),'private_key','synthetic-secret','fixture_row',n),
  jsonb_build_object('snapshot',repeat('b',350)),'=1+1'
FROM app_user u CROSS JOIN generate_series(1,$3) AS n WHERE u.id=$1::uuid`, actorID, action, rowCount)
	call := func(method, path, token, key string, want int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		if key != "" {
			request.Header.Set(idempotency.Header, key)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("%s %s: got %d want %d: %.400s", method, path, response.Code, want, response.Body.String())
		}
		return response
	}
	receipt := func(response *httptest.ResponseRecorder) exportjob.Receipt {
		t.Helper()
		var out exportjob.Receipt
		if response.Body.Len() >= 1024 || json.Unmarshal(response.Body.Bytes(), &out) != nil || out.ExportID == "" {
			t.Fatalf("invalid metadata-only receipt: %.400s", response.Body.String())
		}
		return out
	}
	const submit = "/api/v1/audit-log-exports?action=" + action
	const command = "full-audit-export"
	call(http.MethodPost, submit, admin, "", http.StatusBadRequest)
	job := receipt(call(http.MethodPost, submit, admin, command, http.StatusAccepted))
	replay := receipt(call(http.MethodPost, submit, admin, command, http.StatusAccepted))
	if job.ExportID != replay.ExportID || job.Status != "queued" || job.FileID != "" || job.DownloadURL != "" {
		t.Fatalf("job identity or queued response changed: %#v %#v", job, replay)
	}
	call(http.MethodPost, submit+"-different", admin, command, http.StatusConflict)
	statusPath := auditExportPrefix + job.ExportID
	call(http.MethodGet, statusPath+"/download", admin, "", http.StatusConflict)
	call(http.MethodGet, statusPath, otherActor, "", http.StatusNotFound)

	// 下单后的记录不能进入已固定截止时间的作业。工作器使用事务性作业存储和同一私有对象存储。
	bookmarkExec(t, database, `INSERT INTO audit_log(tenant_id,actor_id,action,target_type,reason,created_at)
SELECT tenant_id,id,$2,'audit_log','late audit',clock_timestamp()+interval '1 second' FROM app_user WHERE id=$1::uuid`, actorID, action)
	handler := auditExportHandler{audits: auth.NewPostgresStore(database)}
	processor, err := exportjob.NewProcessor(exportjob.NewPostgresStore(database), objects, bucket, t.TempDir(), handler.render)
	if err != nil {
		t.Fatal(err)
	}
	if ran, err := processor.RunOnce(t.Context(), "audit-export-http-test"); !ran || err != nil {
		t.Fatalf("worker ran=%v err=%v", ran, err)
	}
	ready := receipt(call(http.MethodGet, statusPath, admin, "", http.StatusOK))
	if ready.Status != "succeeded" || ready.RowCount == nil || *ready.RowCount != rowCount || ready.DownloadURL != statusPath+"/download" {
		t.Fatalf("incorrect completed export receipt: %#v", ready)
	}
	file := call(http.MethodGet, ready.DownloadURL, admin, "", http.StatusOK)
	size := file.Body.Len()
	checksum := sha256.Sum256(file.Body.Bytes())
	if size <= 10<<20 || file.Header().Get("Content-Digest") != "sha-256=:"+base64.StdEncoding.EncodeToString(checksum[:])+":" ||
		file.Header().Get("Cache-Control") != "private, no-store" || !strings.HasPrefix(file.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("download headers or bytes incorrect: size=%d headers=%v", size, file.Header())
	}
	verifyAsyncAuditCSV(t, file.Body.Bytes(), rowCount)
	t.Logf("downloaded %d bytes from %d PostgreSQL audit records", size, rowCount)
	call(http.MethodGet, ready.DownloadURL, otherActor, "", http.StatusNotFound)

	bookmarkExec(t, database, `UPDATE export_job SET created_at=created_at-interval '2 days', expires_at=created_at-interval '1 day' WHERE id=$1`, job.ExportID)
	call(http.MethodGet, ready.DownloadURL, admin, "", http.StatusGone)
	bookmarkExec(t, database, `UPDATE user_role SET deleted_at=clock_timestamp() WHERE user_id=$1::uuid`, actorID)
	call(http.MethodGet, statusPath, admin, "", http.StatusForbidden)
	call(http.MethodGet, ready.DownloadURL, admin, "", http.StatusForbidden)
	var transportRows int
	if err := database.QueryRow(`SELECT count(*) FROM idempotency_record WHERE idempotency_key=$1`, command).Scan(&transportRows); err != nil || transportRows != 0 {
		t.Fatalf("async export used generic body receipt: count=%d %v", transportRows, err)
	}
}

func e2ePrivateExportObjectStorage(t *testing.T) (files.ReconciliationObjectStorage, string) {
	t.Helper()
	endpoint := os.Getenv("EDUGRADE_TEST_MINIO_TLS_ENDPOINT")
	if endpoint == "" {
		t.Log("using in-memory object storage")
		return files.NewMemoryObjectStorage(), "edugrade-story041-e2e"
	}
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("native MinIO export fixture requires a disposable loopback listener")
	}
	cfg := config.MinIOConfig{Endpoint: endpoint, UseSSL: true,
		AccessKey: os.Getenv("EDUGRADE_TEST_MINIO_ACCESS_KEY"), SecretKey: os.Getenv("EDUGRADE_TEST_MINIO_SECRET_KEY"),
		TLSCAFile: os.Getenv("EDUGRADE_TEST_MINIO_TLS_CA_FILE")}
	if cfg.AccessKey == "" || cfg.SecretKey == "" || cfg.TLSCAFile == "" {
		t.Fatal("disposable MinIO credentials and a private TLS CA file are required")
	}
	admin, err := minioadapter.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	bucket := "private-export-e2e-" + uuid.NewString()
	if err := admin.MakeBucket(t.Context(), bucket, minio.MakeBucketOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		for object := range admin.ListObjects(ctx, bucket, minio.ListObjectsOptions{Recursive: true}) {
			if object.Err != nil {
				t.Error(object.Err)
				break
			}
			if err := admin.RemoveObject(ctx, bucket, object.Key, minio.RemoveObjectOptions{}); err != nil {
				t.Error(err)
			}
		}
		if err := admin.RemoveBucket(ctx, bucket); err != nil {
			t.Error(err)
		}
	})
	objects, err := files.NewMinIOObjectStorage(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("using native TLS MinIO object storage")
	return objects, bucket
}

func verifyAsyncAuditCSV(t *testing.T, raw []byte, count int) {
	t.Helper()
	reader := csv.NewReader(bytes.NewReader(raw))
	header, err := reader.Read()
	if err != nil || len(header) != 14 || header[13] != "watermark" {
		t.Fatalf("invalid CSV header: %v %v", header, err)
	}
	seen := make(map[string]bool, count)
	for i := 0; i < count; i++ {
		row, err := reader.Read()
		if err != nil || row[0] == "" || seen[row[0]] || !strings.Contains(row[6], `"private_key":"[REDACTED]"`) ||
			row[8] != "'=1+1" || !strings.Contains(row[13], "EduGrade audit export") {
			t.Fatalf("row %d incomplete or unprotected: %v", i, err)
		}
		seen[row[0]] = true
	}
	if _, err := reader.Read(); !errors.Is(err, io.EOF) {
		t.Fatalf("download contains excess rows: %v", err)
	}
}

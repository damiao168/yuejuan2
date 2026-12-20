package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/imagequality"
	"edugrade-enterprise/services/api-gateway/internal/submission"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestWorkerDirectUploadIntentAndCommitWithPostgresAndMinIO(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" || os.Getenv("EDUGRADE_TEST_MINIO_TLS_ENDPOINT") == "" {
		t.Skip("isolated PostgreSQL and private TLS MinIO fixtures are required")
	}
	database := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, database)
	e2eActivatePostgresDemoUsers(t, database, []string{"tenant_admin"})
	objects, bucket := e2ePrivateExportObjectStorage(t)
	router := e2ePostgresRLSRouterWithFiles(panelRoleRLSPostgresDB(t, database, dsn), maintenanceRLSFixturePool(t, database, dsn), objects, config.FileConfig{
		// 考试夹具先上传合成试卷，Worker 本轮再直传归一化 PNG。
		Bucket: bucket, MaxUploadBytes: 1 << 20, AllowedExtensions: []string{".pdf", ".png"},
	})
	admin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	fixture := e2eCreateStory056AcceptanceFixture(t, database, router, admin, "quality-direct-upload", 1)
	worker := e2eImageQualityWorkerToken(t, database, router)
	ctx := t.Context()
	submissions := submission.NewPostgresStore(database)
	item, err := submissions.Create(ctx, fixture.TenantID, fixture.ExamID, fixture.AdminID, submission.CreateSubmissionInput{
		StudentID: fixture.StudentIDs[0], SourceType: "scanner_upload", ExpectedPageCount: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	page, err := submissions.AddPage(ctx, fixture.TenantID, item.ID, fixture.AdminID, submission.AddPageInput{
		FileAssetID: fixture.PaperFileAssetID, PageNo: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	queued := e2ePostJSON(t, router, http.MethodPost, "/api/v1/submissions/"+item.ID+"/run-quality-check", admin, "", http.StatusAccepted)
	runID := e2eString(t, queued["runs"].([]any)[0].(map[string]any), "id")
	claim := e2eDecodeImageQualityClaim(t, e2eImageQualityClaim(ctx, router, worker, "generic"))
	if len(claim.Tasks) != 1 || claim.Tasks[0].SourceID != runID {
		t.Fatal("image quality task was not claimed")
	}
	task := claim.Tasks[0]
	headers := map[string]string{workerruntime.TaskIDHeader: task.ID, workerruntime.TaskLeaseHeader: task.LeaseToken,
		workerruntime.WorkerServiceHeader: task.WorkerService, workerruntime.WorkerInstanceIDHeader: task.WorkerInstanceID}
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewGray(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(pngData.Bytes()))
	const intentPath = "/api/v1/internal/worker/files/upload-intent"
	input := story056JSON(t, map[string]any{"lease_token": task.LeaseToken, "content_type": "image/png", "byte_size": pngData.Len(),
		"sha256": hash, "pixel_width": 3, "pixel_height": 2})
	e2ePostJSON(t, router, http.MethodPost, intentPath, admin, input, http.StatusForbidden, headers)
	first := e2ePostJSON(t, router, http.MethodPost, intentPath, worker, input, http.StatusCreated, headers)
	id := e2eString(t, first, "file_id")
	replayed := e2ePostJSON(t, router, http.MethodPost, intentPath, worker, input, http.StatusCreated, headers)
	if first["upload_method"] != "PUT" || first["expected_sha256"] != hash || replayed["file_id"] != id {
		t.Fatal("intent retry did not preserve the target and digest")
	}
	commitPath := "/api/v1/internal/worker/files/" + id + "/commit"
	commitInput := story056JSON(t, map[string]string{"lease_token": task.LeaseToken})
	expectAssetCount := func(want int) {
		t.Helper()
		var count int
		if err := database.QueryRowContext(ctx, "SELECT count(*) FROM file_asset WHERE tenant_id=$1::uuid AND id=$2::uuid",
			fixture.TenantID, id).Scan(&count); err != nil || count != want {
			t.Fatalf("committed assets=%d, want %d, err=%v", count, want, err)
		}
	}
	e2ePostJSON(t, router, http.MethodPost, commitPath, worker, commitInput, http.StatusConflict, headers)
	expectAssetCount(0)
	client := privateWorkerPutClient(t)
	send := func(expectedStatus int) {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodPut, e2eString(t, first, "upload_url"), bytes.NewReader(pngData.Bytes()))
		if err != nil {
			t.Fatal("could not construct private object upload")
		}
		for name, value := range first["upload_headers"].(map[string]any) {
			request.Header.Set(name, value.(string))
		}
		request.Header.Del("Content-Length")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal("private TLS upload request failed")
		}
		defer response.Body.Close()
		if response.StatusCode != expectedStatus {
			t.Fatalf("MinIO returned %d, want %d", response.StatusCode, expectedStatus)
		}
	}
	send(http.StatusOK)
	send(http.StatusPreconditionFailed)
	expectAssetCount(0)
	assertCommitDeferred := func(t *testing.T) {
		t.Helper()
		bounded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestCtx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
			defer cancel()
			router.ServeHTTP(w, r.WithContext(requestCtx))
		})
		refused := e2eExpectStatus(t, bounded, http.MethodPost, commitPath, worker, commitInput, http.StatusServiceUnavailable, headers)
		if refused.Header().Get("X-EduGrade-Error-Code") != "worker_upload_object_unavailable" {
			t.Fatalf("unexpected normalized upload error: %s", refused.Body)
		}
		var pending, leaseStillCurrent bool
		var assets int
		err := database.QueryRowContext(t.Context(), `SELECT
 EXISTS (SELECT 1 FROM worker_file_upload_intent WHERE tenant_id=$1 AND id=$2 AND status='pending' AND file_asset_id IS NULL),
 EXISTS (SELECT 1 FROM agent_worker_task WHERE tenant_id=$1 AND id=$3 AND lease_token=$4 AND status IN ('leased','running')),
 (SELECT count(*) FROM file_asset WHERE tenant_id=$1 AND id=$2)`, fixture.TenantID, id, task.ID, task.LeaseToken).
			Scan(&pending, &leaseStillCurrent, &assets)
		if err != nil || !pending || !leaseStillCurrent || assets != 0 {
			t.Fatalf("normalized upload changed after deferral: pending=%t current=%t assets=%d err=%v", pending, leaseStillCurrent, assets, err)
		}
		t.Log("503 preserved the pending intent and current lease without publishing a normalized asset")
	}
	t.Run("normalized_object_lock_preserves_pending_upload", func(t *testing.T) {
		tx, err := database.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		// 与正式删除共享对象键。这里仅持锁模拟竞争，保留已验证的 MinIO 字节供原请求重试。
		var locked bool
		err = tx.QueryRowContext(t.Context(), `SELECT pg_try_advisory_xact_lock(hashtextextended(storage_bucket||':'||storage_key,81701))
FROM worker_file_upload_intent WHERE tenant_id=$1 AND id=$2`, fixture.TenantID, id).Scan(&locked)
		if err != nil || !locked {
			t.Fatalf("could not acquire the private normalized object key: %v", err)
		}
		assertCommitDeferred(t)
	})
	t.Run("normalized_pending_delete_alias_preserves_pending_upload", func(t *testing.T) {
		var aliasID string
		var revision int64
		err := database.QueryRowContext(t.Context(), `INSERT INTO file_asset
 (tenant_id,owner_type,owner_id,original_name,content_type,size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status)
 SELECT tenant_id,'generic',gen_random_uuid(),'synthetic-normalized-alias.png',content_type,size_bytes,sha256,storage_bucket,storage_key,'private',$3::uuid,'active'
 FROM worker_file_upload_intent WHERE tenant_id=$1::uuid AND id=$2::uuid
 RETURNING id::text,revision`, fixture.TenantID, id, fixture.AdminID).Scan(&aliasID, &revision)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := database.ExecContext(context.Background(), `DELETE FROM file_asset WHERE tenant_id=$1 AND id=$2`, fixture.TenantID, aliasID); err != nil {
				t.Error(err)
			}
		})
		scope := auth.AccessScope{TenantID: fixture.TenantID, ActorID: fixture.AdminID, TenantWide: true}
		asset, err := files.NewPostgresStore(database).BeginDelete(t.Context(), scope, aliasID, revision)
		if err != nil || asset.Lifecycle != files.LifecyclePendingDelete {
			t.Fatalf("could not mark normalized fixture alias pending delete: lifecycle=%q err=%v", asset.Lifecycle, err)
		}
		assertCommitDeferred(t)
	})
	readReceipt := func(path, body, key string, status int) {
		t.Helper()
		result := e2ePostJSON(t, router, http.MethodPost, path, worker, body, status, headers)
		file := result[key].(map[string]any)
		if file["id"] != id || file["hash_sha256"] != hash {
			t.Fatal("private asset receipt changed identity or digest")
		}
	}
	readReceipt(commitPath, commitInput, "file", http.StatusOK)
	readReceipt(commitPath, commitInput, "file", http.StatusOK)
	readReceipt(intentPath, input, "existing_file", http.StatusCreated)
	expectAssetCount(1)
	var owner, storedSubmission string
	if err := database.QueryRowContext(ctx, "SELECT owner_id::text,submission_id::text FROM file_asset WHERE id=$1::uuid", id).
		Scan(&owner, &storedSubmission); err != nil || owner != page.ID || storedSubmission != item.ID {
		t.Fatalf("asset ownership does not match the authorized submission: %v", err)
	}
	result := imagequality.ResultInput{LeaseToken: task.LeaseToken, AttemptNo: task.AttemptCount, ResultVersion: "direct-upload-v1",
		ProcessingStatus: imagequality.ProcessingCompleted, QualityStatus: imagequality.QualityFailed,
		NormalizedFileAssetID: id, QualityReport: map[string]any{"blur": 0.8}}
	e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/image-quality/runs/"+runID+"/result",
		worker, story056JSON(t, result), http.StatusOK, headers)
	t.Log("private PUT confirmed, no readable asset before explicit commit, unique receipt reused and image quality result completed")
}

func privateWorkerPutClient(t *testing.T) *http.Client {
	t.Helper()
	certificate, err := os.ReadFile(os.Getenv("EDUGRADE_TEST_MINIO_TLS_CA_FILE"))
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(certificate) {
		t.Fatal("isolated MinIO test CA is invalid")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

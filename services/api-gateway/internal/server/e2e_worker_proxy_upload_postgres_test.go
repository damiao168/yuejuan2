package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestPageProcessingWorkerProxyUploadWithPostgres(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated PostgreSQL fixture is required")
	}
	database := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, database, []string{"tenant_admin"})
	const bucket = "worker-proxy-upload"
	objects := files.NewMemoryObjectStorage()
	router := e2ePostgresRouterWithBucket(database, objects, bucket)
	// 旧 Worker 只发送租约头。预发布开启通用幂等校验，需验证代理上传能依赖文件去重完成重试。
	staging := e2ePostgresRouterWithEnvironment(database, objects, e2ePostgresFileConfig(bucket), false, "staging")
	admin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	worker := auth.LocalWorkerInput{Username: "page_proxy_worker", Password: "SyntheticProxy321!", RoleCode: auth.RolePageProcessingWorker}
	if err := auth.NewPostgresStore(database).ProvisionLocalWorkers(t.Context(), []auth.LocalWorkerInput{worker}); err != nil {
		t.Fatal(err)
	}
	login := story056JSON(t, map[string]string{"tenant_code": "platform", "username": worker.Username, "password": worker.Password, "client_type": "service"})
	token := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", login, http.StatusOK), "access_token")

	t.Run("capture_decode", func(t *testing.T) {
		fixture := e2eCreateStory056AcceptanceFixture(t, database, router, admin, "capture-proxy", 1)
		addFile := func(key string) (string, string) {
			t.Helper()
			body := story056JSON(t, map[string]string{"name": "Synthetic proxy upload " + key, "source_type": "web_upload", "idempotency_key": key})
			batch := e2ePostJSON(t, router, http.MethodPost, "/api/v1/exams/"+fixture.ExamID+"/capture-batches", admin, body, http.StatusCreated)["batch"].(map[string]any)
			batchID := e2eString(t, batch, "id")
			batchPath := "/api/v1/capture-batches/" + batchID
			sourceID, _ := e2eCaptureDirectUploadSource(t, router, admin, fixture, batchID)
			body = story056JSON(t, map[string]string{"file_asset_id": sourceID, "idempotency_key": key})
			file := e2ePostJSON(t, router, http.MethodPost, batchPath+"/files", admin, body, http.StatusCreated)["file"].(map[string]any)
			return e2eString(t, file, "id"), batchPath
		}
		fileID, batchPath := addFile("proxy-capture")
		otherFileID, otherBatchPath := addFile("proxy-capture-other")
		claimDecode := func(fileID, batchPath, instance string) map[string]string {
			t.Helper()
			e2ePostJSON(t, router, http.MethodPost, batchPath+"/process", admin, `{}`, http.StatusOK)
			claim := story056JSON(t, workerruntime.ClaimInput{QueueName: "page-processing", WorkerService: "page-processing",
				WorkerInstanceID: instance, Limit: 1, LeaseSeconds: 300})
			tasks := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/worker/tasks/claim", token, claim, http.StatusOK)["tasks"].([]any)
			if len(tasks) != 1 {
				t.Fatalf("claimed %d tasks, want one decode task", len(tasks))
			}
			task := tasks[0].(map[string]any)
			if task["source_id"] != fileID || task["task_type"] != "capture_file_decode" {
				t.Fatal("page worker did not claim the registered capture file")
			}
			return map[string]string{workerruntime.TaskIDHeader: e2eString(t, task, "id"), workerruntime.TaskLeaseHeader: e2eString(t, task, "lease_token"),
				workerruntime.WorkerServiceHeader: "page-processing", workerruntime.WorkerInstanceIDHeader: instance}
		}
		headers := claimDecode(fileID, batchPath, "capture-proxy-instance")
		const ownerType = "capture_page_decoded"
		png := e2eRegistrationPNG(t, 3, 2, 29)
		// 同考试下的另一份真实原件不在本租约内，考试范围不能替代当前任务来源。
		e2eWorkerProxyPNG(t, staging, token, headers, fixture.ExamID, ownerType, otherFileID, "page-0001.png", png, http.StatusForbidden)
		e2eAssertNoWorkerProxyAsset(t, database, ownerType, otherFileID)
		// 租约保持有效，只改持久化载荷中的来源 ID，验证拒绝来自载荷核对。
		for _, tc := range []struct {
			name  string
			patch map[string]any
		}{
			{"missing", map[string]any{}},
			{"null", map[string]any{"capture_file_id": nil}},
			{"array", map[string]any{"capture_file_id": []string{fileID}}},
			{"malformed", map[string]any{"capture_file_id": "invalid UUID"}},
			{"noncanonical", map[string]any{"capture_file_id": "{" + fileID + "}"}},
			{"other_source", map[string]any{"capture_file_id": otherFileID}},
		} {
			t.Run("payload_id_"+tc.name, func(t *testing.T) {
				taskID := headers[workerruntime.TaskIDHeader]
				if _, err := database.ExecContext(t.Context(), `UPDATE agent_worker_task
SET payload=(payload-'capture_file_id')||$3::jsonb WHERE tenant_id=$1 AND id=$2`,
					fixture.TenantID, taskID, story056JSON(t, tc.patch)); err != nil {
					t.Fatal(err)
				}
				e2eWorkerProxyPNG(t, staging, token, headers, fixture.ExamID, ownerType, fileID, "page-0001.png", png, http.StatusForbidden)
				e2eAssertNoWorkerProxyAsset(t, database, ownerType, fileID)
			})
		}
		if _, err := database.ExecContext(t.Context(), `UPDATE agent_worker_task
SET payload=payload||$3::jsonb WHERE tenant_id=$1 AND id=$2`, fixture.TenantID, headers[workerruntime.TaskIDHeader],
			story056JSON(t, map[string]string{"capture_file_id": fileID})); err != nil {
			t.Fatal(err)
		}
		asset := e2eWorkerProxyPNG(t, staging, token, headers, fixture.ExamID, ownerType, fileID, "page-0001.png", png, http.StatusCreated)
		e2eAssertWorkerProxyAsset(t, database, router, admin, asset, files.CreateAssetInput{
			TenantID: fixture.TenantID, SchoolID: fixture.SchoolID, ExamID: fixture.ExamID,
			OwnerType: ownerType, OwnerID: fileID, UploadedBy: fixture.AdminID,
		}, png)
		duplicate := e2eWorkerProxyPNG(t, staging, token, headers, fixture.ExamID, ownerType, fileID, "page-0001.png", png, http.StatusConflict)
		if duplicate.ID != asset.ID {
			t.Fatalf("duplicate resolved to %s, want %s", duplicate.ID, asset.ID)
		}
		otherHeaders := claimDecode(otherFileID, otherBatchPath, "capture-proxy-other-instance")
		e2eWorkerProxyPNG(t, staging, token, otherHeaders, fixture.ExamID, ownerType, fileID, "page-0001.png", png, http.StatusForbidden)
	})

	t.Run("page_registration", func(t *testing.T) {
		fixture := e2eCreateRegistrationDirectFixture(t, database, router, admin)
		submissionID, pageID, _ := e2eSeedRegistrationDirectSource(t, database, objects, bucket, fixture, e2eRegistrationPNG(t, 100, 100, 10))
		runID, taskID, _, headers := e2eClaimRegistrationDirectTask(t, router, fixture, admin, token, submissionID, pageID)
		otherSubmission, _, _ := e2eSeedRegistrationDirectSource(t, database, objects, bucket, fixture, e2eRegistrationPNG(t, 100, 100, 11))
		otherRuns := e2ePostJSON(t, router, http.MethodPost, "/api/v1/submissions/"+otherSubmission+"/process-pages", admin, `{}`, http.StatusAccepted)["runs"].([]any)
		if len(otherRuns) != 1 {
			t.Fatalf("queued %d registration runs for the other submission, want one", len(otherRuns))
		}
		otherRunID := e2eString(t, otherRuns[0].(map[string]any), "id")
		outputs := []struct {
			ownerType, name string
			png             []byte
		}{
			{"page_registration_output", "registered.png", e2eRegistrationPNG(t, 100, 100, 20)},
			{"answer_segment_crop", "segment-0001.png", e2eRegistrationPNG(t, 20, 20, 30)},
		}
		for _, out := range outputs {
			e2eWorkerProxyPNG(t, staging, token, headers, fixture.exam, out.ownerType, otherRunID, out.name, out.png, http.StatusForbidden)
			e2eAssertNoWorkerProxyAsset(t, database, out.ownerType, otherRunID)
			asset := e2eWorkerProxyPNG(t, staging, token, headers, fixture.exam, out.ownerType, runID, out.name, out.png, http.StatusCreated)
			e2eAssertWorkerProxyAsset(t, database, router, admin, asset, files.CreateAssetInput{
				TenantID: fixture.tenant, SchoolID: fixture.school, ExamID: fixture.exam, SubmissionID: submissionID,
				OwnerType: out.ownerType, OwnerID: runID, UploadedBy: fixture.admin,
			}, out.png)
			duplicate := e2eWorkerProxyPNG(t, staging, token, headers, fixture.exam, out.ownerType, runID, out.name, out.png, http.StatusConflict)
			if duplicate.ID != asset.ID {
				t.Fatalf("%s duplicate resolved to %s, want %s", out.ownerType, duplicate.ID, asset.ID)
			}
		}
		t.Run("does_not_take_over_direct_reservation", func(t *testing.T) {
			png := e2eRegistrationPNG(t, 100, 100, 22)
			out := outputs[0]
			store := files.NewPostgresStore(database)
			pending, err := store.CreatePending(t.Context(), files.CreateAssetInput{
				TenantID: fixture.tenant, SchoolID: fixture.school, ExamID: fixture.exam, SubmissionID: submissionID,
				OwnerType: out.ownerType, OwnerID: runID, UploadedBy: fixture.admin, Visibility: "private",
				OriginalName: out.name, ContentType: "image/png", SizeBytes: int64(len(png)), HashSHA256: fmt.Sprintf("%x", sha256.Sum256(png)),
				StorageBucket: bucket, StorageKey: "tenant/" + fixture.tenant + "/worker-upload/test-registered.png",
			})
			if err != nil {
				t.Fatal(err)
			}
			e2eWorkerProxyPNG(t, staging, token, headers, fixture.exam, out.ownerType, runID, out.name, png, http.StatusForbidden)
			var lifecycle string
			var revision int64
			err = database.QueryRowContext(t.Context(), `SELECT lifecycle_status,revision FROM file_asset WHERE tenant_id=$1 AND id=$2`,
				fixture.tenant, pending.ID).Scan(&lifecycle, &revision)
			if err != nil || lifecycle != files.LifecyclePendingUpload || revision != pending.Revision {
				t.Fatalf("proxy changed the direct reservation: lifecycle=%q revision=%d err=%v", lifecycle, revision, err)
			}
		})
		t.Run("lease_expires_during_object_write", func(t *testing.T) {
			// 用新的摘要进入真实对象写入。对象保存后立即让租约到期，测试文件激活时的权限边界。
			png := e2eRegistrationPNG(t, 100, 100, 21)
			var objectKey string
			expiringObjects := e2eWorkerProxyPutHook{
				ReconciliationObjectStorage: objects,
				afterPut: func(ctx context.Context, key string) error {
					if objectKey != "" {
						return fmt.Errorf("unexpected second object write for expired lease")
					}
					objectKey = key
					ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
					defer cancel()
					result, err := database.ExecContext(ctx, `UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE tenant_id=$1 AND id=$2`, fixture.tenant, taskID)
					if err != nil {
						return err
					}
					if count, err := result.RowsAffected(); err != nil || count != 1 {
						return fmt.Errorf("expire worker lease affected %d tasks: %v", count, err)
					}
					return nil
				},
			}
			expiringRouter := e2ePostgresRouterWithEnvironment(database, expiringObjects, e2ePostgresFileConfig(bucket), false, "staging")
			out := outputs[0]
			rec := e2ePostWorkerProxyPNG(t, expiringRouter, token, headers, fixture.exam, out.ownerType, runID, out.name, png)
			if rec.Code != http.StatusForbidden && rec.Code != http.StatusConflict {
				t.Fatalf("upload after lease expiry returned %d: %s", rec.Code, rec.Body)
			}
			var response map[string]json.RawMessage
			if err := json.NewDecoder(rec.Body).Decode(&response); err != nil || response["file"] != nil || response["existing_file"] != nil {
				t.Fatalf("upload after lease expiry did not return an error without a file receipt: %v, %v", response, err)
			}
			var lifecycle, storedKey string
			err := database.QueryRowContext(t.Context(), `SELECT lifecycle_status,storage_key FROM file_asset
WHERE tenant_id=$1 AND owner_type=$2 AND owner_id=$3 AND hash_sha256=$4 AND deleted_at IS NULL`,
				fixture.tenant, out.ownerType, runID, fmt.Sprintf("%x", sha256.Sum256(png))).Scan(&lifecycle, &storedKey)
			if err != nil || objectKey == "" || storedKey != objectKey || lifecycle == files.LifecycleActive {
				t.Fatalf("expired upload lifecycle %q, object key %q, written key %q: %v", lifecycle, storedKey, objectKey, err)
			}
			// 同校管理员也不能用常规上传绕过一个待确认 Worker 产物的租约校验。
			e2eWorkerProxyPNG(t, staging, admin, map[string]string{"Idempotency-Key": "worker-proxy-expired-human"}, fixture.exam,
				out.ownerType, runID, out.name, png, http.StatusForbidden)
			// 即使 MinIO 中的图片完整，通用巡检也不能替已过期的 Worker 启用产物。
			if _, err = database.ExecContext(t.Context(), `UPDATE file_asset SET created_at=clock_timestamp()-interval '2 hours'
WHERE tenant_id=$1 AND storage_key=$2 AND lifecycle_status='pending_upload'`, fixture.tenant, objectKey); err != nil {
				t.Fatalf("age pending upload for repair scan: %v", err)
			}
			reconciler := files.NewReconciler(database, objects)
			run, err := reconciler.Run(t.Context(), files.ReconciliationOptions{Bucket: bucket, Repair: true, StaleAfter: time.Hour})
			if err != nil {
				t.Fatalf("repair scan for expired proxy upload: %v", err)
			}
			var retained string
			var repaired bool
			err = database.QueryRowContext(t.Context(), `SELECT a.lifecycle_status,f.repaired FROM file_reconciliation_finding f
JOIN file_asset a ON a.id=f.file_asset_id AND a.tenant_id=f.tenant_id
WHERE f.run_id=$1 AND f.tenant_id=$2 AND f.storage_key=$3 AND f.code='worker_proxy_upload_pending'`, run.ID, fixture.tenant, objectKey).Scan(&retained, &repaired)
			if err != nil || retained != files.LifecyclePendingUpload || repaired {
				t.Fatalf("repair scan changed expired upload: lifecycle=%q repaired=%v err=%v", retained, repaired, err)
			}
			// 原先已启用的同任务产物也不能用过期租约取回重复回执。
			e2eWorkerProxyPNG(t, staging, token, headers, fixture.exam, out.ownerType, runID, out.name, out.png, http.StatusForbidden)
		})
	})
}

type e2eWorkerProxyPutHook struct {
	files.ReconciliationObjectStorage
	afterPut func(context.Context, string) error
}

func (s e2eWorkerProxyPutHook) Put(ctx context.Context, bucket, key string, body io.Reader, size int64, contentType string) error {
	if err := s.ReconciliationObjectStorage.Put(ctx, bucket, key, body, size, contentType); err != nil {
		return err
	}
	return s.afterPut(ctx, key)
}

func e2eWorkerProxyPNG(t *testing.T, router http.Handler, token string, headers map[string]string, examID, ownerType, ownerID, name string, png []byte, want int) files.FileResponse {
	t.Helper()
	rec := e2ePostWorkerProxyPNG(t, router, token, headers, examID, ownerType, ownerID, name, png)
	if rec.Code != want {
		t.Fatalf("upload %s/%s returned %d, want %d: %s", ownerType, ownerID, rec.Code, want, rec.Body)
	}
	var response struct {
		File         files.FileResponse `json:"file"`
		ExistingFile files.FileResponse `json:"existing_file"`
		Error        struct{ Code string }
	}
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode upload %s response: %v", ownerType, err)
	}
	asset := response.File
	if want == http.StatusForbidden {
		if asset.ID != "" || response.ExistingFile.ID != "" {
			t.Fatalf("rejected upload %s returned a file receipt", ownerType)
		}
		return files.FileResponse{}
	}
	if want == http.StatusConflict {
		if response.Error.Code != "duplicate_file" {
			t.Fatalf("upload %s returned conflict %q, want duplicate_file", ownerType, response.Error.Code)
		}
		asset = response.ExistingFile
	}
	if asset.ID == "" || asset.HashSHA256 != fmt.Sprintf("%x", sha256.Sum256(png)) {
		t.Fatalf("upload %s did not return its file ID and digest", ownerType)
	}
	return asset
}

func e2ePostWorkerProxyPNG(t *testing.T, router http.Handler, token string, headers map[string]string, examID, ownerType, ownerID, name string, png []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	// 兼容页面 worker 现有表单。请求只传来源、类型和考试，目标学校和答卷由后端解析。
	for field, value := range map[string]string{"owner_type": ownerType, "owner_id": ownerID, "exam_id": examID} {
		if err := form.WriteField(field, value); err != nil {
			t.Fatal(err)
		}
	}
	part, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {fmt.Sprintf(`form-data; name="file"; filename="%s"`, name)},
		"Content-Type":        {"image/png"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(png); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/files", &body)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", form.FormDataContentType())
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, request)
	return rec
}

func e2eAssertWorkerProxyAsset(t *testing.T, database *sql.DB, router http.Handler, admin string, receipt files.FileResponse, want files.CreateAssetInput, png []byte) {
	t.Helper()
	asset, err := files.NewPostgresStore(database).Get(t.Context(), want.TenantID, receipt.ID)
	if err != nil {
		t.Fatalf("cannot read persistent %s asset: %v", want.OwnerType, err)
	}
	if asset.SchoolID != want.SchoolID || asset.ExamID != want.ExamID || asset.SubmissionID != want.SubmissionID ||
		asset.OwnerType != want.OwnerType || asset.OwnerID != want.OwnerID || asset.UploadedBy != want.UploadedBy ||
		asset.HashSHA256 != receipt.HashSHA256 || asset.Visibility != "private" || !strings.HasPrefix(asset.StorageKey, "tenant/"+want.TenantID+"/files/worker-proxy/") {
		t.Fatalf("wrong persistent scope or uploader for %s: %+v", want.OwnerType, asset)
	}
	download := e2eExpectStatus(t, router, http.MethodGet, "/api/v1/files/"+asset.ID+"/download", admin, "", http.StatusOK)
	if !bytes.Equal(download.Body.Bytes(), png) {
		t.Fatalf("downloaded %s bytes differ from the uploaded PNG", want.OwnerType)
	}
}

func e2eAssertNoWorkerProxyAsset(t *testing.T, database *sql.DB, ownerType, ownerID string) {
	t.Helper()
	var count int
	err := database.QueryRowContext(t.Context(), "SELECT count(*) FROM file_asset WHERE owner_type=$1 AND owner_id=$2::uuid", ownerType, ownerID).Scan(&count)
	if err != nil || count != 0 {
		t.Fatalf("wrong-source upload left %d %s assets: %v", count, ownerType, err)
	}
}

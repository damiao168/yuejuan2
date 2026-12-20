package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
	"time"

	"codeberg.org/go-pdf/fpdf"
	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestCaptureDecodeDirectUploadWithPostgresAndMinIO(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" || os.Getenv("EDUGRADE_TEST_MINIO_TLS_ENDPOINT") == "" {
		t.Skip("isolated PostgreSQL and private TLS MinIO fixtures are required")
	}
	database := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, database)
	e2eActivatePostgresDemoUsers(t, database, []string{"tenant_admin"})
	objects, bucket := e2ePrivateExportObjectStorage(t)
	// 低权限网关覆盖批次、原件、解码页写入以及平台 Worker 的来源租户绑定。
	router := e2ePostgresRLSRouterWithFiles(panelRoleRLSPostgresDB(t, database, dsn), maintenanceRLSFixturePool(t, database, dsn), objects, config.FileConfig{
		Bucket: bucket, MaxUploadBytes: 1 << 20, AllowedExtensions: []string{".pdf", ".png"},
	})
	admin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	fixture := e2eCreateStory056AcceptanceFixture(t, database, router, admin, "capture-direct", 1)
	ctx := t.Context()
	worker := auth.LocalWorkerInput{Username: "capture_direct_worker", Password: "SyntheticCapture321!", RoleCode: auth.RolePageProcessingWorker}
	if err := auth.NewPostgresStore(database).ProvisionLocalWorkers(ctx, []auth.LocalWorkerInput{worker}); err != nil {
		t.Fatal(err)
	}
	login := story056JSON(t, map[string]string{"tenant_code": "platform", "username": worker.Username, "password": worker.Password, "client_type": "service"})
	workerToken := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", login, http.StatusOK), "access_token")

	batch := e2ePostJSON(t, router, http.MethodPost, "/api/v1/exams/"+fixture.ExamID+"/capture-batches", admin,
		`{"name":"Synthetic PDF direct upload","source_type":"web_upload","idempotency_key":"capture-direct-batch"}`, http.StatusCreated)["batch"].(map[string]any)
	batchID := e2eString(t, batch, "id")
	batchPath := "/api/v1/capture-batches/" + batchID
	sourceID, sourcePDF := e2eCaptureDirectUploadSource(t, router, admin, fixture, batchID)
	registration := story056JSON(t, map[string]string{"file_asset_id": sourceID, "idempotency_key": "capture-direct-file"})
	file := e2ePostJSON(t, router, http.MethodPost, batchPath+"/files", admin, registration, http.StatusCreated)["file"].(map[string]any)
	fileID := e2eString(t, file, "id")
	e2ePostJSON(t, router, http.MethodPost, batchPath+"/process", admin, `{}`, http.StatusOK)

	claim := story056JSON(t, workerruntime.ClaimInput{QueueName: "page-processing", WorkerService: "page-processing",
		WorkerInstanceID: "capture-direct-instance", Limit: 1, LeaseSeconds: 300})
	tasks := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/worker/tasks/claim", workerToken, claim, http.StatusOK)["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("page-processing claims = %d, want 1", len(tasks))
	}
	task := tasks[0].(map[string]any)
	if task["source_id"] != fileID || task["task_type"] != "capture_file_decode" {
		t.Fatal("worker did not claim the registered PDF decoding task")
	}
	taskID := e2eString(t, task, "id")
	lease := e2eString(t, task, "lease_token")
	headers := map[string]string{workerruntime.TaskIDHeader: taskID, workerruntime.TaskLeaseHeader: lease,
		workerruntime.WorkerServiceHeader: "page-processing", workerruntime.WorkerInstanceIDHeader: "capture-direct-instance"}
	source := e2eExpectStatus(t, router, http.MethodGet, "/api/v1/files/"+sourceID+"/download", workerToken, "", http.StatusOK, headers)
	if !bytes.Equal(source.Body.Bytes(), sourcePDF) {
		t.Fatal("the active worker lease did not receive the original PDF bytes")
	}

	internalFilePath := "/api/v1/internal/capture/files/" + fileID
	intentPath := internalFilePath + "/upload-intents"
	commitInput := story056JSON(t, map[string]string{"lease_token": lease})
	result := capture.FileResultInput{TaskID: taskID, LeaseToken: lease, ResultVersion: "synthetic-capture-direct-v1",
		DecoderProfile: "pdfium-pillow-v1", DetectedContentType: "application/pdf", OriginalPageCount: 2}
	objectClient := privateWorkerPutClient(t)
	pageImages := make([][]byte, 0, 2)
	for index := 1; index <= 2; index++ {
		// 用两张不同的合成 PNG 模拟解码产物，避免资产去重掩盖第二页的提交。
		img := image.NewGray(image.Rect(0, 0, 3, 2))
		img.SetGray(0, 0, color.Gray{Y: uint8(index)})
		var output bytes.Buffer
		if err := png.Encode(&output, img); err != nil {
			t.Fatal(err)
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(output.Bytes()))
		input := story056JSON(t, map[string]any{"lease_token": lease, "source_index": index, "content_type": "image/png",
			"byte_size": output.Len(), "sha256": digest, "pixel_width": img.Bounds().Dx(), "pixel_height": img.Bounds().Dy()})
		signed := e2ePostJSON(t, router, http.MethodPost, intentPath, workerToken, input, http.StatusCreated, headers)
		id, ok := signed["intent_id"].(string)
		if !ok || id == "" || signed["expected_sha256"] != digest || signed["verified"] != false || signed["upload_method"] != http.MethodPut {
			t.Fatalf("page %d did not receive a pending intent for its digest", index)
		}
		commitPath := intentPath + "/" + id + "/commit"
		if index == 1 {
			e2eExpectStatus(t, router, http.MethodPost, commitPath, workerToken, commitInput, http.StatusConflict, headers)
		}
		e2ePutCaptureDirectImage(t, objectClient, signed, output.Bytes())
		for range 2 {
			confirmed := e2ePostJSON(t, router, http.MethodPost, commitPath, workerToken, commitInput, http.StatusOK, headers)
			if confirmed["intent_id"] != id || confirmed["expected_sha256"] != digest || confirmed["verified"] != true || confirmed["upload_url"] != nil {
				t.Fatalf("page %d confirmation changed its receipt or reissued a signed URL", index)
			}
		}
		// 单页确认只记录校验事实。两页一起完成前，普通下载和元数据路由都看不到新资产。
		filePath := "/api/v1/files/" + id
		e2eExpectStatus(t, router, http.MethodGet, filePath, admin, "", http.StatusNotFound)
		e2eExpectStatus(t, router, http.MethodGet, filePath+"/download", admin, "", http.StatusNotFound)
		pageImages = append(pageImages, output.Bytes())
		result.Pages = append(result.Pages, capture.DecodedPageInput{SourceIndex: index, UploadIntentID: id, SHA256: digest,
			Width: img.Bounds().Dx(), Height: img.Bounds().Dy()})
	}
	if result.Pages[0].UploadIntentID == result.Pages[1].UploadIntentID {
		t.Fatal("both page positions reused a single intent")
	}
	assertFacts := func(t *testing.T, want [6]int) {
		t.Helper()
		var got [6]int
		err := database.QueryRowContext(ctx, `WITH pages AS (
 SELECT submission_page_id FROM capture_page WHERE tenant_id=$1 AND capture_file_id=$2 AND deleted_at IS NULL
), quality_runs AS (
 SELECT q.id FROM submission_page_quality_run q JOIN pages p ON p.submission_page_id=q.submission_page_id
 WHERE q.tenant_id=$1 AND q.deleted_at IS NULL
)
SELECT (SELECT count(*) FROM file_asset WHERE tenant_id=$1 AND owner_id=$2 AND owner_type='capture_page_decoded' AND lifecycle_status='active' AND deleted_at IS NULL),
 (SELECT count(*) FROM pages), (SELECT count(*) FROM quality_runs),
 (SELECT count(*) FROM agent_worker_task t JOIN quality_runs q ON q.id=t.source_id WHERE t.tenant_id=$1 AND t.source_type='image_quality_run'),
 (SELECT count(*) FROM capture_decode_upload_intent WHERE tenant_id=$1 AND task_id=$3 AND status='committed'),
 (SELECT count(*) FROM audit_log WHERE tenant_id=$1 AND action='capture_file.decoded' AND target_id=$2)`, fixture.TenantID, fileID, taskID).
			Scan(&got[0], &got[1], &got[2], &got[3], &got[4], &got[5])
		if err != nil || got != want {
			t.Fatalf("assets, pages, quality runs, quality tasks, committed intents and audit counts = %v, want %v: %v", got, want, err)
		}
	}
	assertFacts(t, [6]int{})
	resultPath := internalFilePath + "/result"
	callback := story056JSON(t, result)
	firstIntent := result.Pages[0].UploadIntentID
	assertPublicationDeferred := func(t *testing.T) {
		t.Helper()
		bounded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
			defer cancel()
			router.ServeHTTP(w, r.WithContext(ctx))
		})
		refused := e2eExpectStatus(t, bounded, http.MethodPost, resultPath, workerToken, callback, http.StatusServiceUnavailable, headers)
		if refused.Header().Get("X-EduGrade-Error-Code") != "capture_decode_upload_object_unavailable" {
			t.Fatalf("unexpected decode publication error: %s", refused.Body)
		}
		assertFacts(t, [6]int{})
		var verified int
		var leaseStillCurrent bool
		err := database.QueryRowContext(t.Context(), `SELECT
 (SELECT count(*) FROM capture_decode_upload_intent WHERE tenant_id=$1 AND task_id=$2 AND status='verified' AND file_asset_id IS NULL),
 EXISTS (SELECT 1 FROM agent_worker_task WHERE tenant_id=$1 AND id=$2 AND lease_token=$3 AND status IN ('leased','running'))`,
			fixture.TenantID, taskID, lease).Scan(&verified, &leaseStillCurrent)
		if err != nil || verified != 2 || !leaseStillCurrent {
			t.Fatalf("decode deferral changed verified intents or lease: verified=%d current=%t err=%v", verified, leaseStillCurrent, err)
		}
		t.Log("503 preserved both verified intents and the current lease without assets, pages, quality tasks or completion audit")
	}
	t.Run("object_key_contention_preserves_unpublished_decode", func(t *testing.T) {
		tx, err := database.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		// 持有正式删除端使用的键，只模拟竞争，不执行对象删除。
		var locked bool
		err = tx.QueryRowContext(t.Context(), `SELECT pg_try_advisory_xact_lock(hashtextextended(storage_bucket||':'||storage_key,81701))
FROM capture_decode_upload_intent WHERE tenant_id=$1 AND id=$2`, fixture.TenantID, firstIntent).Scan(&locked)
		if err != nil || !locked {
			t.Fatalf("could not acquire the private fixture object key: %v", err)
		}
		assertPublicationDeferred(t)
	})
	t.Run("pending_delete_alias_preserves_unpublished_decode", func(t *testing.T) {
		var aliasID string
		var revision int64
		err := database.QueryRowContext(t.Context(), `INSERT INTO file_asset
 (tenant_id,owner_type,owner_id,original_name,content_type,size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status)
 SELECT tenant_id,'generic',gen_random_uuid(),'synthetic-decode-alias.png',content_type,size_bytes,sha256,storage_bucket,storage_key,'private',$3::uuid,'active'
 FROM capture_decode_upload_intent WHERE tenant_id=$1::uuid AND id=$2::uuid
 RETURNING id::text,revision`, fixture.TenantID, firstIntent, fixture.AdminID).Scan(&aliasID, &revision)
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
			t.Fatalf("could not mark decode fixture alias pending delete: lifecycle=%q err=%v", asset.Lifecycle, err)
		}
		assertPublicationDeferred(t)
	})
	completed := e2ePostJSON(t, router, http.MethodPost, resultPath, workerToken, callback, http.StatusOK, headers)
	if file := completed["file"].(map[string]any); file["status"] != "completed" || e2eFloat(t, file, "page_count") != 2 {
		t.Fatalf("PDF decode completion did not record two pages: %+v", file)
	}
	assertFacts(t, [6]int{2, 2, 2, 2, 2, 1})
	receiptStore := workerruntime.NewPostgresStore(database)
	before, err := receiptStore.Get(ctx, fixture.TenantID, taskID)
	if err != nil || before.Status != workerruntime.StatusSucceeded || before.ResultPayloadHash == "" {
		t.Fatalf("missing persisted decode receipt: %v", err)
	}
	// 模拟 Worker 丢失首次结果响应，使用相同租约和同一正文重放，确认不重新物化业务结果。
	if replay := e2ePostJSON(t, router, http.MethodPost, resultPath, workerToken, callback, http.StatusOK, headers); !reflect.DeepEqual(replay, completed) {
		t.Fatalf("identical result replay changed the capture file: %+v", replay)
	}
	assertFacts(t, [6]int{2, 2, 2, 2, 2, 1})
	after, err := receiptStore.Get(ctx, fixture.TenantID, taskID)
	if err != nil || after.Revision != before.Revision || after.ResultPayloadHash != before.ResultPayloadHash {
		t.Fatalf("result replay replaced the persisted receipt: %v", err)
	}
	for index, page := range result.Pages {
		var attached string
		err := database.QueryRowContext(ctx, `SELECT p.decoded_file_asset_id::text
FROM capture_page p JOIN submission_page s ON s.tenant_id=p.tenant_id AND s.id=p.submission_page_id AND s.file_asset_id=p.decoded_file_asset_id
WHERE p.tenant_id=$1 AND p.capture_file_id=$2 AND p.source_index=$3`, fixture.TenantID, fileID, page.SourceIndex).Scan(&attached)
		if err != nil || attached != page.UploadIntentID {
			t.Fatalf("page %d did not attach its own verified PNG: %v", page.SourceIndex, err)
		}
		filePath := "/api/v1/files/" + page.UploadIntentID
		asset := e2eGetJSON(t, router, filePath, admin, http.StatusOK)["file"].(map[string]any)
		if asset["owner_id"] != fileID || asset["hash_sha256"] != page.SHA256 {
			t.Fatalf("page %d became an asset with a different owner or digest", page.SourceIndex)
		}
		download := e2eExpectStatus(t, router, http.MethodGet, filePath+"/download", admin, "", http.StatusOK)
		if !bytes.Equal(download.Body.Bytes(), pageImages[index]) {
			t.Fatalf("page %d download did not return the verified PNG bytes", page.SourceIndex)
		}
	}
	t.Log("two private PDF page uploads verified before publication; identical completion replay kept two pages and two quality tasks")
}

func e2eCaptureDirectUploadSource(t *testing.T, router http.Handler, admin string, fixture story056AcceptanceFixture, batchID string) (string, []byte) {
	t.Helper()
	pdf := fpdf.New("P", "mm", "A6", "")
	pdf.SetFont("Helvetica", "", 12)
	for index := 1; index <= 2; index++ {
		pdf.AddPage()
		pdf.Text(10, 15, fmt.Sprintf("Synthetic capture page %d", index))
	}
	var source bytes.Buffer
	if err := pdf.Output(&source); err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for field, value := range map[string]string{"owner_type": "capture_batch", "owner_id": batchID, "exam_id": fixture.ExamID, "school_id": fixture.SchoolID} {
		if err := form.WriteField(field, value); err != nil {
			t.Fatal(err)
		}
	}
	part, err := form.CreateFormFile("file", "synthetic-capture-source.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(source.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/files", &body)
	request.Header.Set("Authorization", "Bearer "+admin)
	request.Header.Set("Content-Type", form.FormDataContentType())
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, request)
	if rec.Code != http.StatusCreated {
		t.Fatalf("synthetic capture source upload = %d: %s", rec.Code, rec.Body)
	}
	var response struct {
		File struct{ ID string } `json:"file"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil || response.File.ID == "" {
		t.Fatalf("synthetic capture source upload did not return its file ID: %v", err)
	}
	return response.File.ID, source.Bytes()
}

func e2ePutCaptureDirectImage(t *testing.T, client *http.Client, receipt map[string]any, png []byte) {
	t.Helper()
	uploadURL, hasURL := receipt["upload_url"].(string)
	headers, hasHeaders := receipt["upload_headers"].(map[string]any)
	if !hasURL || !hasHeaders || len(headers) != 4 {
		t.Fatal("capture intent did not return a complete PUT ticket")
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPut, uploadURL, bytes.NewReader(png))
	if err != nil {
		t.Fatal("invalid signed capture PUT destination")
	}
	digest := sha256.Sum256(png)
	wantHeaders := map[string]string{"Content-Type": "image/png", "Content-Length": fmt.Sprint(len(png)),
		"If-None-Match": "*", "X-Amz-Checksum-Sha256": base64.StdEncoding.EncodeToString(digest[:])}
	for name, raw := range headers {
		canonical := http.CanonicalHeaderKey(name)
		value, ok := raw.(string)
		if !ok || value == "" || value != wantHeaders[canonical] || request.Header.Get(canonical) != "" {
			t.Fatal("capture PUT ticket has invalid or repeated signed headers")
		}
		request.Header.Set(canonical, value)
	}
	request.Header.Del("Content-Length")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal("private TLS capture PUT failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("private TLS capture PUT = %d, want %d", response.StatusCode, http.StatusOK)
	}
}

package server

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/files"
)

func e2eCheckRegistrationDirectCleanup(t *testing.T, database *sql.DB, dsn string, router http.Handler, objects files.ReconciliationObjectStorage,
	bucket string, fixture registrationDirectFixture, admin, workerToken, ordinaryID string, ordinaryPNG []byte) {
	t.Helper()
	ctx := db.WithTenantMaintenance(t.Context())
	maintenanceDB := maintenanceRLSFixturePool(t, database, dsn)
	reconciler := files.NewReconciler(maintenanceDB, objects)
	objectClient := privateWorkerPutClient(t)

	type verifiedPage struct {
		id, taskID, intentPath, prepareBody string
		png                                 []byte
		headers                             map[string]string
		ticket                              map[string]any
	}
	verifyPage := func(shade uint8) verifiedPage {
		t.Helper()
		png := e2eRegistrationPNG(t, 100, 100, shade)
		submissionID, pageID, _ := e2eSeedRegistrationDirectSource(t, database, objects, bucket, fixture, png)
		runID, taskID, lease, headers := e2eClaimRegistrationDirectTask(t, router, fixture, admin, workerToken, submissionID, pageID)
		intentPath := "/api/v1/internal/page-registration-runs/" + runID + "/upload-intents"
		digest := fmt.Sprintf("%x", sha256.Sum256(png))
		body := story056JSON(t, map[string]any{"lease_token": lease, "slot_kind": "registered_page", "slot_key": "page",
			"content_type": "image/png", "byte_size": len(png), "sha256": digest})
		ticket := e2eRegistrationUploadJSON(t, router, intentPath, workerToken, body, http.StatusCreated, headers)
		id, _ := ticket["intent_id"].(string)
		if id == "" {
			t.Fatal("registration upload ticket omitted its intent ID")
		}
		e2ePutCaptureDirectImage(t, objectClient, ticket, png)
		commitBody := story056JSON(t, map[string]string{"lease_token": lease})
		verified := e2eRegistrationUploadJSON(t, router, intentPath+"/"+id+"/commit", workerToken, commitBody, http.StatusOK, headers)
		if verified["verified"] != true || verified["intent_id"] != id || verified["expected_sha256"] != digest || verified["upload_url"] != nil {
			t.Fatal("signed registration object did not receive its verification receipt")
		}
		return verifiedPage{id: id, taskID: taskID, intentPath: intentPath, prepareBody: body, png: png, headers: headers, ticket: ticket}
	}
	retained := verifyPage(60)
	target := verifyPage(70)

	updateFixture := func(want int64, query string, args ...any) {
		t.Helper()
		result, err := database.ExecContext(t.Context(), query, args...)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := result.RowsAffected(); err != nil || got != want {
			t.Fatalf("aged %d fixture rows, want %d: %v", got, want, err)
		}
	}
	checkIntent := func(id, wantStatus string, wantCleaned bool) (key string) {
		t.Helper()
		var storedBucket, state string
		var cleaned, claimed bool
		err := database.QueryRowContext(t.Context(), `
SELECT storage_bucket,storage_key,status,cleaned_at IS NOT NULL,cleanup_retry_after IS NOT NULL
FROM registration_upload_intent WHERE id=$1`, id).Scan(&storedBucket, &key, &state, &cleaned, &claimed)
		if err != nil || storedBucket != bucket || state != wantStatus || cleaned != wantCleaned || claimed {
			t.Fatalf("registration intent %s state=%s cleaned=%t claimed=%t: %v", id, state, cleaned, claimed, err)
		}
		return key
	}
	checkObject := func(key string, wantSize int) {
		t.Helper()
		info, err := objects.Stat(ctx, bucket, key)
		if wantSize == 0 {
			if !errors.Is(err, files.ErrObjectNotFound) {
				t.Fatalf("expired registration object %s still present or could not be read: %v", key, err)
			}
			return
		}
		if err != nil || info.SizeBytes != int64(wantSize) {
			t.Fatalf("registration object %s size=%d want=%d: %v", key, info.SizeBytes, wantSize, err)
		}
	}
	checkRetained := func() {
		t.Helper()
		checkObject(checkIntent(retained.id, "verified", false), len(retained.png))
		checkObject(checkIntent(ordinaryID, "committed", false), len(ordinaryPNG))
	}
	cleanup := func(want int) {
		t.Helper()
		if count, err := reconciler.CleanupExpiredRegistrationUploads(ctx, bucket, 10); err != nil || count != want {
			t.Fatalf("registration cleanup removed %d objects, want %d: %v", count, want, err)
		}
	}

	// 测试只回拨数据库时间字段来跨过回收宽限期。MinIO 仍按签发时的真实时间校验 PUT。
	updateFixture(3, `UPDATE registration_upload_intent
SET created_at=clock_timestamp()-interval '32 minutes',expires_at=clock_timestamp()-interval '30 minutes'
WHERE id IN ($1,$2,$3)`, retained.id, target.id, ordinaryID)
	checkObject(checkIntent(target.id, "verified", false), len(target.png))
	cleanup(0)
	checkObject(checkIntent(target.id, "verified", false), len(target.png))
	checkRetained()

	// 两个任务原本都绑定活动租约。仅让目标租约过期，区分租约保护和普通资产保护。
	updateFixture(1, `UPDATE agent_worker_task
SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, target.taskID)
	e2eRegistrationUploadJSON(t, router, target.intentPath, workerToken, target.prepareBody, http.StatusForbidden, target.headers)
	cleanup(1)
	targetKey := checkIntent(target.id, "expired", true)
	checkObject(targetKey, 0)
	checkRetained()

	// 重放仍在 MinIO 有效期内的原签名模拟迟到的 PUT。清理台账已完成，修复须通过对象键重新领取。
	e2ePutCaptureDirectImage(t, objectClient, target.ticket, target.png)
	options := files.ReconciliationOptions{Bucket: bucket}
	report, err := reconciler.Run(ctx, options)
	if err != nil || report.Status != "completed" || report.ScannedObjects == 0 {
		t.Fatalf("report on late registration PUT: status=%s scanned=%d err=%v", report.Status, report.ScannedObjects, err)
	}
	var orphan bool
	if err := database.QueryRowContext(t.Context(), `SELECT EXISTS (
SELECT 1 FROM file_reconciliation_finding
WHERE run_id=$1 AND storage_bucket=$2 AND storage_key=$3 AND code='orphan_object'
)`, report.ID, bucket, targetKey).Scan(&orphan); err != nil || orphan {
		t.Fatalf("late registration PUT was treated as an ordinary orphan: %t %v", orphan, err)
	}
	checkObject(targetKey, len(target.png))
	options.Repair = true
	repair, err := reconciler.Run(ctx, options)
	if err != nil || repair.Status != "completed" {
		t.Fatalf("repair late registration PUT: status=%s err=%v", repair.Status, err)
	}
	checkObject(checkIntent(target.id, "expired", true), 0)
	checkRetained()
	download := e2eExpectStatus(t, router, http.MethodGet, "/api/v1/files/"+ordinaryID+"/download", admin, "", http.StatusOK)
	if !bytes.Equal(download.Body.Bytes(), ordinaryPNG) {
		t.Fatal("published ordinary crop changed after registration cleanup and repair")
	}
	t.Log("active lease and committed crop survived cleanup; expired object removed, late signed PUT removed by repair")
}

// 上传响应可能含完整签名。测试失败时只记录状态和结构错误，拒绝请求的响应也不能带签名。
func e2eRegistrationUploadJSON(t *testing.T, router http.Handler, path, token, body string, want int, headers map[string]string) map[string]any {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code >= http.StatusBadRequest && bytes.Contains(bytes.ToLower(response.Body.Bytes()), []byte("x-amz-signature")) {
		t.Fatal("registration upload error response exposed a signature")
	}
	if response.Code != want {
		t.Fatalf("registration upload response status=%d, want %d", response.Code, want)
	}
	var result map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result == nil {
		t.Fatal("registration upload response was not a JSON object")
	}
	if response.Code >= http.StatusBadRequest && (result["upload_url"] != nil || result["upload_headers"] != nil) {
		t.Fatal("registration upload error response contained PUT ticket fields")
	}
	return result
}

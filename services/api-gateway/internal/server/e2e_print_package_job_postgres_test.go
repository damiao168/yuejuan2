package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/exportjob"
	"github.com/google/uuid"
)

func TestPostgresAsyncPrintPackageFollowsLiveLedger(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for print package acceptance")
	}
	database := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, database)
	e2eActivatePostgresDemoUsers(t, database, []string{"tenant_admin"})
	objects, bucket := e2ePrivateExportObjectStorage(t)
	router := e2ePostgresRouterWithBucket(database, objects, bucket)
	token := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	const largePageCount = capture.MaxSynchronousPrintPackagePages + 1
	fixture := e2eCreateStory056AcceptanceFixture(t, database, router, token, uuid.NewString(), largePageCount+1)
	layout := e2eStory060ConfirmedPrintLayout(t, router, token, fixture.TemplateID)
	issue := func(students []string, label string) (batchID, sheetID string) {
		t.Helper()
		result := e2ePostJSON(t, router, http.MethodPost, "/api/v1/answer-sheet-templates/"+fixture.TemplateID+"/student-barcodes", token,
			story056JSON(t, map[string]any{"student_ids": students, "idempotency_key": label, "qr_layout": layout}), http.StatusOK)["barcodes"].(map[string]any)
		sheet := result["students"].([]any)[0].(map[string]any)
		return e2eString(t, result, "print_batch_id"), e2eString(t, sheet, "sheet_serial")
	}
	smallBatch, _ := issue(fixture.StudentIDs[:1], "print-package-small-e2e")
	largeBatch, revokedSheet := issue(fixture.StudentIDs[1:], "print-package-large-e2e")
	small := "/api/v1/answer-sheet-print-batches/" + smallBatch
	large := "/api/v1/answer-sheet-print-batches/" + largeBatch
	inline := e2ePostJSON(t, router, http.MethodPost, small+"/package-jobs", token, "", http.StatusOK)
	if inline["status"] != "inline" || inline["page_count"] != float64(1) || inline["export_id"] != nil {
		t.Fatalf("small batch should download inline: %#v", inline)
	}
	e2eExpectStatus(t, router, http.MethodGet, small+"/package.pdf", token, "", http.StatusOK)
	oldDownload := e2eGetJSON(t, router, large+"/package.pdf", token, http.StatusConflict)
	if oldDownload["error"].(map[string]any)["code"] != "print_package_async_required" {
		t.Fatalf("large batch rendered on the old route: %#v", oldDownload)
	}
	receipt := func(response map[string]any) exportjob.Receipt {
		t.Helper()
		var out exportjob.Receipt
		if err := json.Unmarshal([]byte(story056JSON(t, response)), &out); err != nil || out.ExportID == "" {
			t.Fatalf("invalid print package receipt: %#v (%v)", response, err)
		}
		return out
	}
	jobsPath := large + "/package-jobs"
	queued := receipt(e2ePostJSON(t, router, http.MethodPost, jobsPath, token, "", http.StatusAccepted))
	replay := receipt(e2ePostJSON(t, router, http.MethodPost, jobsPath, token, "", http.StatusAccepted,
		map[string]string{"Idempotency-Key": "different-client-key"}))
	if queued.Status != "queued" || queued.ExportID != replay.ExportID || queued.DownloadURL != "" {
		t.Fatalf("enqueue and replay must share one queued job: %#v, %#v", queued, replay)
	}
	statusPath := jobsPath + "/" + queued.ExportID
	downloadPath := statusPath + "/download"
	e2eExpectStatus(t, router, http.MethodGet, small+"/package-jobs/"+queued.ExportID, token, "", http.StatusNotFound)
	e2eExpectStatus(t, router, http.MethodGet, downloadPath, "", "", http.StatusUnauthorized)
	e2eExpectStatus(t, router, http.MethodGet, downloadPath, token, "", http.StatusConflict)

	jobs := exportjob.NewPrintPackageStore(database)
	handler := &printPackageJobHandler{jobs: jobs, capture: capture.NewPostgresStoreWithBarcodeKeyring(database, e2eBarcodeKeyring(), objects), objects: objects}
	worker, err := exportjob.NewProcessor(jobs, objects, bucket, t.TempDir(), handler.render)
	if err != nil {
		t.Fatal(err)
	}
	if ran, err := worker.RunOnce(t.Context(), "print-package-e2e"); !ran || err != nil {
		t.Fatalf("worker ran=%v: %v", ran, err)
	}
	ready := receipt(e2eGetJSON(t, router, statusPath, token, http.StatusOK))
	if ready.Status != "succeeded" || ready.DownloadURL != downloadPath || ready.PageCount == nil || *ready.PageCount != largePageCount || ready.RowCount != nil {
		t.Fatalf("invalid print artifact receipt: %#v", ready)
	}
	download := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, downloadPath, nil)
	request.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(download, request)
	payload := download.Body.Bytes()
	digest := sha256.Sum256(payload)
	if download.Code != http.StatusOK || download.Header().Get("Content-Type") != "application/pdf" ||
		download.Header().Get("Content-Length") != strconv.Itoa(len(payload)) ||
		download.Header().Get("Content-Digest") != "sha-256=:"+base64.StdEncoding.EncodeToString(digest[:])+":" ||
		download.Header().Get("Cache-Control") != "private, no-store" || hex.EncodeToString(digest[:]) != ready.SHA256 ||
		bytes.Count(payload, []byte("/Type /Page\n")) != largePageCount {
		t.Fatalf("download did not return the complete private PDF: status=%d bytes=%d headers=%v", download.Code, len(payload), download.Header())
	}
	t.Logf("authenticated print job produced and downloaded %d pages, %d PDF bytes", largePageCount, len(payload))
	// 已撤销的实体答题卡不能借已生成文件再次打印。下载必须读取当前台账。
	e2ePostJSON(t, router, http.MethodPost, "/api/v1/answer-sheet-print-sheets/"+revokedSheet+"/revoke", token,
		`{"reason":"synthetic print lifecycle check"}`, http.StatusOK)
	e2eExpectStatus(t, router, http.MethodGet, downloadPath, token, "", http.StatusConflict)
}

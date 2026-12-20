package server

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/exportjob"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/report"
	"edugrade-enterprise/services/api-gateway/internal/scorerelease"
	"github.com/google/uuid"
)

func TestPostgresAsyncReportExportRetainsOriginalRelease(t *testing.T) {
	database, _, token, fixture, _, _ := repairFixture(t)
	objects, bucket := e2ePrivateExportObjectStorage(t)
	router := e2ePostgresRouterWithBucket(database, objects, bucket)
	ctx := t.Context()
	releases := scorerelease.NewService(scorerelease.NewPostgresStore(database, nil))
	publish := func(key string, score int) string {
		t.Helper()
		release, err := releases.Create(ctx, fixture.TenantID, fixture.ExamID, fixture.AdminID,
			scorerelease.CreateInput{Source: scorerelease.SourceMigration, Reason: "async export fixture", IdempotencyKey: key})
		if err != nil {
			t.Fatal(err)
		}
		bookmarkExec(t, database, `UPDATE score_release_item SET total_score=$2 WHERE release_id=$1::uuid`, release.ID, score)
		// 直接固定两次已发布快照。验收目标是导出读取与命令重放，发布业务有独立测试。
		bookmarkExec(t, database, `UPDATE score_release SET status='published',published_at=now(),published_by=$2::uuid
WHERE id=$1::uuid AND status='draft'`, release.ID, fixture.AdminID)
		bookmarkExec(t, database, `INSERT INTO score_release_current(tenant_id,exam_id,release_id) VALUES($1::uuid,$2::uuid,$3::uuid)
ON CONFLICT(tenant_id,exam_id) DO UPDATE SET release_id=excluded.release_id`, fixture.TenantID, fixture.ExamID, release.ID)
		return release.ID
	}
	call := func(method, path, key string, expected int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		if key != "" {
			request.Header.Set(idempotency.Header, key)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != expected {
			t.Fatalf("%s %s: got %d want %d: %.300s", method, path, response.Code, expected, response.Body.String())
		}
		return response
	}
	receipt := func(response *httptest.ResponseRecorder) exportjob.Receipt {
		t.Helper()
		var result exportjob.Receipt
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Body.Len() >= 1024 || result.ExportID == "" {
			t.Fatalf("invalid export receipt: %.300s", response.Body.String())
		}
		return result
	}

	firstRelease := publish("export-release-first", 1)
	path := "/api/v1/exams/" + fixture.ExamID + "/report-exports"
	const key = "exam-report-export-command"
	call(http.MethodPost, path, "", http.StatusBadRequest)
	first := receipt(call(http.MethodPost, path, key, http.StatusAccepted))
	if first.Status != "queued" {
		t.Fatalf("new task status was %s", first.Status)
	}
	secondRelease := publish("export-release-second", 3)
	if secondRelease == firstRelease {
		t.Fatal("test released only one version")
	}
	replay := receipt(call(http.MethodPost, path, key, http.StatusAccepted))
	if replay.ExportID != first.ExportID {
		t.Fatalf("release change created a new export: first=%s replay=%s", first.ExportID, replay.ExportID)
	}
	var stored string
	if err := database.QueryRow(`SELECT parameters->>'release_id' FROM export_job WHERE id=$1::uuid`, first.ExportID).Scan(&stored); err != nil || stored != firstRelease {
		t.Fatalf("expected original snapshot %s, got %s: %v", firstRelease, stored, err)
	}
	another := uuid.NewString()
	bookmarkExec(t, database, `INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
SELECT $2::uuid,tenant_id,school_id,'异步报表另一考试',subject,exam_type,total_score,'draft',grading_mode,publish_policy,created_by
FROM exam WHERE id=$1::uuid`, fixture.ExamID, another)
	otherPath := "/api/v1/exams/" + another + "/report-exports"
	call(http.MethodGet, otherPath+"/"+first.ExportID, "", http.StatusNotFound)
	call(http.MethodPost, otherPath, key, http.StatusConflict)
	call(http.MethodGet, path+"/"+first.ExportID+"/download", "", http.StatusConflict)

	jobs := exportjob.NewPostgresStore(database)
	modules := ApplicationModules{ReportExports: &reportExportHandler{reports: report.NewPostgresStore(database)}}
	worker, err := exportjob.NewProcessor(jobs, objects, bucket, t.TempDir(), modules.renderPrivateExport)
	if err != nil {
		t.Fatal(err)
	}
	if ran, err := worker.RunOnce(ctx, "exam-report-export-test"); !ran || err != nil {
		t.Fatalf("shared worker did not process report: ran=%v error=%v", ran, err)
	}
	ready := receipt(call(http.MethodGet, path+"/"+first.ExportID, "", http.StatusOK))
	if ready.Status != "succeeded" || ready.DownloadURL != path+"/"+first.ExportID+"/download" || ready.RowCount == nil {
		t.Fatalf("invalid published receipt: %#v", ready)
	}
	file := call(http.MethodGet, ready.DownloadURL, "", http.StatusOK)
	rows, err := csv.NewReader(file.Body).ReadAll()
	if err != nil || int64(len(rows)) != *ready.RowCount+1 || len(rows) < 3 ||
		strings.Join(rows[2][:3], ",") != "overview,average,1.00" || file.Header().Get("Content-Digest") == "" {
		t.Fatalf("CSV did not use the original published result: %v %v", rows, err)
	}
	var transportRows int
	if err := database.QueryRow(`SELECT count(*) FROM idempotency_record WHERE idempotency_key=$1`, key).Scan(&transportRows); err != nil || transportRows != 0 {
		t.Fatalf("async report used generic body cache: count=%d err=%v", transportRows, err)
	}
	bookmarkExec(t, database, `UPDATE exam SET archived_at=clock_timestamp(),archived_by=$2::uuid,archive_reason='export archive fixture'
WHERE id=$1::uuid`, fixture.ExamID, fixture.AdminID)
	if archived := call(http.MethodPost, path, "exam-report-after-archive", http.StatusConflict); !strings.Contains(archived.Body.String(), "exam_archived") {
		t.Fatalf("archived exam did not retain its submit guard: %s", archived.Body.String())
	}
	bookmarkExec(t, database, `UPDATE user_role SET deleted_at=clock_timestamp() WHERE user_id=$1::uuid`, fixture.AdminID)
	call(http.MethodGet, ready.DownloadURL, "", http.StatusForbidden)
}

package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/imagequality"
	"edugrade-enterprise/services/api-gateway/internal/submission"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestImageQualityWorkerClaimsShareActivationAndLease(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is not set")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)
	e2eActivatePostgresDemoUsers(t, db, []string{"tenant_admin"})
	// 首个请求在学校范围等来源行锁时，另一请求仍需一条业务连接完成认证。
	primary := panelRoleRLSPostgresDB(t, db, dsn)
	primary.SetMaxOpenConns(2)
	router := e2ePostgresRLSRouter(primary, maintenanceRLSFixturePool(t, db, dsn))
	adminToken := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	fixture := e2eCreateStory056AcceptanceFixture(t, db, router, adminToken, "quality-claim", 2)
	// 部署中的平台 Worker 跨租户认领；答卷和运行保留在学校租户，回调仍须绑定同一来源。
	workerToken := e2eImageQualityWorkerToken(t, db, router)
	submissions := submission.NewPostgresStore(db)
	runtime := workerruntime.NewPostgresStore(db)
	quality := imagequality.NewPostgresStore(db)
	asset, err := files.NewPostgresStore(db).Get(t.Context(), fixture.TenantID, fixture.PaperFileAssetID)
	if err != nil {
		t.Fatal(err)
	}

	for i, winningRoute := range []string{"generic", "legacy"} {
		t.Run(winningRoute, func(t *testing.T) {
			item, err := submissions.Create(t.Context(), fixture.TenantID, fixture.ExamID, fixture.AdminID, submission.CreateSubmissionInput{
				StudentID: fixture.StudentIDs[i], SourceType: "scanner_upload", ExpectedPageCount: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			page, err := submissions.AddPage(t.Context(), fixture.TenantID, item.ID, fixture.AdminID, submission.AddPageInput{FileAssetID: asset.ID, PageNo: 1})
			if err != nil {
				t.Fatal(err)
			}
			queued := e2ePostJSON(t, router, http.MethodPost, "/api/v1/submissions/"+item.ID+"/run-quality-check", adminToken, "", http.StatusAccepted)
			runID := e2eString(t, queued["runs"].([]any)[0].(map[string]any), "id")
			runs, err := quality.ListRunsForPage(t.Context(), fixture.TenantID, page.ID)
			if err != nil || len(runs) != 1 || runs[0].ID != runID {
				t.Fatalf("page lookup did not return only its queued run: %+v %v", runs, err)
			}
			compactPageID := strings.ReplaceAll(page.ID, "-", "")
			if runs, err := quality.ListRunsForPage(t.Context(), fixture.TenantID, compactPageID); err != nil || len(runs) != 0 {
				t.Fatalf("noncanonical page ID must not broaden the original text match: %+v %v", runs, err)
			}
			if _, err := quality.GetRun(t.Context(), fixture.TenantID, strings.ReplaceAll(runID, "-", "")); !errors.Is(err, imagequality.ErrNotFound) {
				t.Fatalf("noncanonical run ID must remain not found: %v", err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			// 锁住来源运行，让先到的路由取到 Runtime 租约但尚不能激活来源。此时另一条路由须返回空批次。
			lock, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Rollback()
			var lockedID string
			if err := lock.QueryRowContext(ctx, `SELECT id::text FROM submission_page_quality_run WHERE id=$1 FOR UPDATE`, runID).Scan(&lockedID); err != nil {
				t.Fatal(err)
			}
			firstResponse := make(chan *httptest.ResponseRecorder, 1)
			go func() { firstResponse <- e2eImageQualityClaim(ctx, router, workerToken, winningRoute) }()
			leased := e2eWaitForImageQualityClaimLease(t, ctx, runtime, fixture.TenantID, runID, firstResponse)
			losingRoute := "legacy"
			if winningRoute == "legacy" {
				losingRoute = "generic"
			}
			loser := e2eDecodeImageQualityClaim(t, e2eImageQualityClaim(ctx, router, workerToken, losingRoute))
			if len(loser.Tasks)+len(loser.Jobs) != 0 || (loser.Tasks != nil) != (losingRoute == "generic") || (loser.Jobs != nil) != (losingRoute == "legacy") {
				t.Fatalf("%s claim must have an empty response array: %+v", losingRoute, loser)
			}
			if err := lock.Rollback(); err != nil {
				t.Fatal(err)
			}
			var winner imageQualityClaimResponse
			select {
			case response := <-firstResponse:
				winner = e2eDecodeImageQualityClaim(t, response)
			case <-ctx.Done():
				t.Fatalf("%s claim did not finish after releasing source lock: %v", winningRoute, ctx.Err())
			}

			wantJob := imagequality.ClaimedJob{
				RuntimeTaskID: leased.ID, ExamID: fixture.ExamID, RunID: runID, SubmissionID: item.ID, SubmissionPageID: page.ID,
				PageNo: page.PageNo, SourceFileAssetID: asset.ID, SourceSHA256: asset.HashSHA256, DownloadURL: "/api/v1/files/" + asset.ID + "/download",
				LeaseToken: leased.LeaseToken, AttemptNo: 1, Profile: imagequality.DefaultProfile(),
			}
			active, err := quality.GetRun(ctx, fixture.TenantID, runID)
			if err != nil || active.ProcessingStatus != imagequality.ProcessingProcessing || active.LeaseToken != leased.LeaseToken ||
				active.AttemptNo != 1 || active.WorkerInstanceID != winningRoute || active.LeaseExpiresAt == nil {
				t.Fatalf("source run should hold the winning attempt: %+v %v", active, err)
			}
			wantJob.LeaseExpiresAt = *active.LeaseExpiresAt
			assertImageQualityClaimResponse(t, winner, winningRoute, fixture.TenantID, wantJob)
			running, err := runtime.GetBySource(ctx, fixture.TenantID, "image_quality_run", runID)
			if err != nil || running.Status != workerruntime.StatusRunning || running.LeaseToken != wantJob.LeaseToken ||
				running.LeaseExpiresAt == nil || !running.LeaseExpiresAt.Equal(wantJob.LeaseExpiresAt) {
				t.Fatalf("runtime and source must hold the same activated lease: %+v %v", running, err)
			}

			headers := map[string]string{
				workerruntime.TaskIDHeader: wantJob.RuntimeTaskID, workerruntime.TaskLeaseHeader: wantJob.LeaseToken,
				workerruntime.WorkerServiceHeader: "image-quality-worker", workerruntime.WorkerInstanceIDHeader: winningRoute,
			}
			result := imagequality.ResultInput{LeaseToken: wantJob.LeaseToken, AttemptNo: wantJob.AttemptNo,
				ResultVersion: "claim-cutover-v1", ProcessingStatus: imagequality.ProcessingCompleted, QualityStatus: imagequality.QualityReview}
			response := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/image-quality/runs/"+runID+"/result", workerToken, story056JSON(t, result), http.StatusOK, headers)
			if response["run"].(map[string]any)["processing_status"] != imagequality.ProcessingCompleted {
				t.Fatalf("source callback should complete the run: %+v", response)
			}
			completed, err := runtime.Get(ctx, fixture.TenantID, wantJob.RuntimeTaskID)
			if err != nil || completed.Status != workerruntime.StatusSucceeded || completed.AttemptCount != 1 || len(completed.Attempts) != 1 {
				t.Fatalf("callback should finish the sole runtime attempt: %+v %v", completed, err)
			}
			pages, err := submissions.ListPages(ctx, fixture.TenantID, item.ID)
			if err != nil || len(pages) != 1 || pages[0].LatestQualityRunID != runID || pages[0].QualityStatus != imagequality.QualityReview {
				t.Fatalf("callback should project the winning result onto the page: %+v %v", pages, err)
			}
		})
	}
}

func e2eImageQualityWorkerToken(t *testing.T, db *sql.DB, router http.Handler) string {
	t.Helper()
	const username = "claim_image_quality_worker"
	hash, err := auth.HashPassword(e2ePassword)
	if err != nil {
		t.Fatal(err)
	}
	var userID string
	if err := db.QueryRowContext(t.Context(), `INSERT INTO app_user(tenant_id, username, display_name, password_hash, status)
VALUES($1, $2, 'Synthetic image quality worker', $3, 'active') RETURNING id::text`, auth.PlatformTenantID, username, hash).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO user_role(tenant_id, user_id, role_id, data_scope)
		SELECT tenant_id, $2, id, '{"scope":"service"}' FROM role WHERE tenant_id=$1 AND code=$3`, auth.PlatformTenantID, userID, auth.RoleImageQualityWorker); err != nil {
		t.Fatal(err)
	}
	login := story056JSON(t, map[string]string{"tenant_code": "platform", "username": username, "password": e2ePassword, "client_type": "service"})
	return e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", login, http.StatusOK), "access_token")
}

func e2eImageQualityClaim(ctx context.Context, router http.Handler, token, route string) *httptest.ResponseRecorder {
	path := "/api/v1/internal/image-quality/jobs/claim"
	body := `{"worker_instance_id":"legacy","limit":1,"lease_seconds":300}`
	if route == "generic" {
		path = "/api/v1/internal/worker/tasks/claim"
		body = `{"queue_name":"image-quality","worker_service":"image-quality-worker","worker_instance_id":"generic","limit":1,"lease_seconds":300}`
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func e2eWaitForImageQualityClaimLease(t *testing.T, ctx context.Context, runtime *workerruntime.PostgresStore, tenantID, runID string, response <-chan *httptest.ResponseRecorder) workerruntime.Task {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case early := <-response:
			t.Fatalf("claim returned before source activation: %d %s", early.Code, early.Body.String())
		case <-ctx.Done():
			t.Fatalf("waiting for runtime lease: %v", ctx.Err())
		case <-ticker.C:
			task, err := runtime.GetBySource(ctx, tenantID, "image_quality_run", runID)
			if err != nil {
				t.Fatal(err)
			}
			if task.Status == workerruntime.StatusLeased {
				return task
			}
		}
	}
}

type imageQualityClaimResponse struct {
	Jobs  []imagequality.ClaimedJob `json:"jobs"`
	Tasks []workerruntime.Task      `json:"tasks"`
}

func e2eDecodeImageQualityClaim(t *testing.T, rec *httptest.ResponseRecorder) imageQualityClaimResponse {
	t.Helper()
	var response imageQualityClaimResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &response) != nil {
		t.Fatalf("claim returned %d %s", rec.Code, rec.Body.String())
	}
	return response
}

func assertImageQualityClaimResponse(t *testing.T, response imageQualityClaimResponse, route, tenantID string, want imagequality.ClaimedJob) {
	t.Helper()
	if route == "legacy" {
		if response.Tasks != nil || len(response.Jobs) != 1 {
			t.Fatalf("legacy claim must return its activated job: %+v, want %+v", response, want)
		}
		got := response.Jobs[0]
		got.LeaseExpiresAt, want.LeaseExpiresAt = got.LeaseExpiresAt.UTC(), want.LeaseExpiresAt.UTC()
		if got != want {
			t.Fatalf("legacy claim must preserve the job fields: %+v, want %+v", got, want)
		}
		return
	}
	if response.Jobs != nil || len(response.Tasks) != 1 {
		t.Fatalf("generic claim must return one runtime task: %+v", response)
	}
	task := response.Tasks[0]
	if task.ID != want.RuntimeTaskID || task.TenantID != tenantID || task.SourceID != want.RunID || task.SourceType != "image_quality_run" || task.TaskType != "image_quality" ||
		task.QueueName != "image-quality" || task.Status != workerruntime.StatusRunning || task.WorkerService != "image-quality-worker" ||
		task.WorkerInstanceID != route || task.AttemptCount != want.AttemptNo || task.LeaseToken != want.LeaseToken ||
		task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.Equal(want.LeaseExpiresAt) {
		t.Fatalf("generic claim must expose the activated lease: %+v", task)
	}
	wantPayload := map[string]any{
		"exam_id": want.ExamID, "run_id": want.RunID, "submission_id": want.SubmissionID, "submission_page_id": want.SubmissionPageID,
		"page_no": float64(want.PageNo), "source_file_asset_id": want.SourceFileAssetID, "source_sha256": want.SourceSHA256, "download_url": want.DownloadURL,
		"profile_name": want.Profile.Name, "profile_version": want.Profile.Version, "profile_config_hash": want.Profile.ConfigHash,
		"metric_schema_version": want.Profile.MetricSchemaVersion, "report_schema_version": want.Profile.ReportSchemaVersion,
	}
	if !reflect.DeepEqual(task.Payload, wantPayload) {
		t.Fatalf("generic claim must expose source-derived payload: %+v, want %+v", task.Payload, wantPayload)
	}
}

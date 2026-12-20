package server

import (
	"database/sql"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/processing"
)

func TestProcessingProjectionTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	maintenance := maintenanceRLSFixturePool(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	token := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	session := createExamBlueprintSession(t, router, token)
	tenant, school, actor := e2eString(t, session, "tenant_id"), e2eString(t, session, "school_id"), e2eString(t, session, "created_by")
	examID := e2eString(t, session["exams"].([]any)[0].(map[string]any), "id")
	summaryPath := "/api/v1/exams/" + examID + "/processing/summary"
	ctx := t.Context()
	tenantCtx := db.WithTenant(ctx, tenant)
	type projectionCursor struct {
		requested, projected int64
		projectedAt          sql.NullTime
		leaseReleased        bool
	}
	readCursor := func() projectionCursor {
		t.Helper()
		var cursor projectionCursor
		err := runtime.QueryRowContext(tenantCtx, `
SELECT requested_version, projected_version, projected_at, lease_owner IS NULL AND lease_expires_at IS NULL
FROM processing_projection_cursor WHERE tenant_id=$1 AND exam_id=$2`, tenant, examID).
			Scan(&cursor.requested, &cursor.projected, &cursor.projectedAt, &cursor.leaseReleased)
		if err != nil {
			t.Fatalf("read processing cursor in the request tenant: %v", err)
		}
		return cursor
	}

	// 由受限网关写入答卷和页面，覆盖同一写事务中游标首次登记及随后更新的两个分支。
	submission := e2ePostJSON(t, router, http.MethodPost, "/api/v1/exams/"+examID+"/submissions", token,
		`{"candidate_no":"PROJECTION-RLS","source_type":"pdf_upload","expected_page_count":1}`,
		http.StatusCreated)["submission"].(map[string]any)
	submissionID := e2eString(t, submission, "id")
	created := readCursor()
	if created.requested != 1 || created.projected != 0 || created.projectedAt.Valid || !created.leaseReleased {
		t.Fatalf("submission write did not create a pending cursor: %+v", created)
	}
	asset, err := files.NewPostgresStore(admin).Create(ctx, files.CreateAssetInput{
		TenantID: tenant, ExamID: examID, SubmissionID: submissionID, OwnerType: "submission", OwnerID: submissionID,
		OriginalName: "processing.png", ContentType: "image/png", SizeBytes: 1, HashSHA256: strings.Repeat("a", 64),
		StorageBucket: "projection-tests", StorageKey: "processing.png", Visibility: "tenant", UploadedBy: actor,
	})
	if err != nil {
		t.Fatal(err)
	}
	page := e2ePostJSON(t, router, http.MethodPost, "/api/v1/submissions/"+submissionID+"/pages", token,
		story056JSON(t, map[string]any{"file_asset_id": asset.ID, "page_no": 1}), http.StatusCreated)["page"].(map[string]any)
	pageID := e2eString(t, page, "id")
	queued := readCursor()
	if queued.requested <= created.requested || queued.projected != 0 {
		t.Fatalf("page write did not advance the pending version: %+v -> %+v", created, queued)
	}
	// 来源触发器登记版本。只推迟夹具自带的其他考试，让维护连接实际领取并应用这一个版本。
	bookmarkExec(t, admin, `UPDATE processing_projection_cursor SET available_at='infinity' WHERE exam_id<>$1`, examID)
	projector := processing.NewProjector(processing.NewPostgresStore(maintenance), processing.ProjectorOptions{
		Owner: "processing-rls-test", LeaseTTL: time.Minute,
	})
	project := func(version int64) projectionCursor {
		t.Helper()
		worked, runErr := projector.RunOnce(db.WithTenantMaintenance(ctx))
		if runErr != nil || !worked {
			t.Fatalf("maintenance projector did not apply a queued version: worked=%v err=%v", worked, runErr)
		}
		current := readCursor()
		if current.requested != version || current.projected != version || !current.projectedAt.Valid || !current.leaseReleased {
			t.Fatalf("processing cursor did not finish version %d: %+v", version, current)
		}
		return current
	}
	completed := project(queued.requested)

	summary := e2eGetJSON(t, router, summaryPath, token, http.StatusOK)["summary"].(map[string]any)
	if summary["total_pages"] != float64(1) || summary["blocked_pages"] != float64(1) {
		t.Fatalf("gateway did not read the projected page: %#v", summary)
	}
	list := e2eGetJSON(t, router, "/api/v1/processing/exceptions?exam_id="+examID, token, http.StatusOK)
	// 状态行可见时游标仍可能被错误过滤。两个读取入口都应返回维护 Worker 写入的时间。
	for field, response := range map[string]map[string]any{"generated_at": summary, "projected_at": list} {
		stamp, err := time.Parse(time.RFC3339Nano, e2eString(t, response, field))
		if err != nil || !stamp.Equal(completed.projectedAt.Time) {
			t.Fatalf("%s did not expose the applied projection time %v: %v (err=%v)", field, completed.projectedAt.Time, stamp, err)
		}
	}
	if after := readCursor(); after.requested != completed.requested || after.projected != completed.projected ||
		!after.projectedAt.Valid || !after.projectedAt.Time.Equal(completed.projectedAt.Time) || !after.leaseReleased {
		t.Fatalf("processing GET requests changed the cursor: %+v -> %+v", completed, after)
	}
	exceptions := list["exceptions"].([]any)
	if len(exceptions) != 1 {
		t.Fatalf("gateway did not read the projected exception: %#v", list)
	}
	exception := exceptions[0].(map[string]any)
	if exception["code"] != string(processing.IssueMissingIdentity) || exception["page_id"] != pageID {
		t.Fatalf("wrong projected exception: %#v", exception)
	}
	exceptionID := e2eString(t, exception, "id")
	exceptionPath := "/api/v1/processing/exceptions/" + exceptionID

	for _, scope := range []string{"", tenant, auth.PlatformTenantID, tenant, ""} {
		want := 0
		if scope == tenant {
			want = 3
		}
		var count int
		err := runtime.QueryRowContext(db.WithTenant(ctx, scope), `
SELECT (SELECT count(*) FROM submission_page_processing_state WHERE page_id=$1)
     + (SELECT count(*) FROM operational_exception WHERE id=$2)
     + (SELECT count(*) FROM processing_projection_cursor WHERE exam_id=$3)`, pageID, exceptionID, examID).Scan(&count)
		if err != nil || count != want {
			t.Fatalf("wrong processing visibility for %q: count=%d want=%d err=%v", scope, count, want, err)
		}
	}

	resolved := e2ePostJSON(t, router, http.MethodPost, exceptionPath+"/resolve", token, `{"resolution":"operator_confirmed"}`,
		http.StatusOK, map[string]string{"Idempotency-Key": "processing-rls-resolve"})["exception"].(map[string]any)
	if resolved["status"] != "resolved" || resolved["resolution"] != "operator_confirmed" {
		t.Fatalf("gateway did not preserve the operator decision: %#v", resolved)
	}
	var auditCount int
	err = admin.QueryRowContext(ctx, `
SELECT count(*) FROM audit_log a JOIN audit_log_scope scope ON scope.audit_id=a.id
WHERE a.tenant_id=$1 AND scope.school_id=$2 AND scope.exam_id=$3 AND a.target_id=$4
  AND a.action='processing.exception_resolved'`, tenant, school, examID, exceptionID).Scan(&auditCount)
	if err != nil || auditCount != 1 {
		t.Fatalf("resolution audit did not retain school and exam scope: rows=%d err=%v", auditCount, err)
	}

	// 删除来源页后只移除当前页状态，已由人工结案的历史仍归原考试。
	deleted, err := runtime.ExecContext(tenantCtx, `UPDATE submission_page SET deleted_at=now(),updated_at=now() WHERE tenant_id=$1 AND id=$2`, tenant, pageID)
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := deleted.RowsAffected(); err != nil || rows != 1 {
		t.Fatalf("source page deletion affected %d rows: %v", rows, err)
	}
	queued = readCursor()
	if queued.requested <= completed.requested || queued.projected != completed.projected {
		t.Fatalf("source deletion did not queue a new version: %+v -> %+v", completed, queued)
	}
	project(queued.requested)
	summary = e2eGetJSON(t, router, summaryPath, token, http.StatusOK)["summary"].(map[string]any)
	if summary["total_pages"] != float64(0) {
		t.Fatalf("deleted source still has a current page state: %#v", summary)
	}
	var resolution string
	err = runtime.QueryRowContext(db.WithTenant(ctx, tenant), `
SELECT resolution FROM operational_exception WHERE id=$1 AND status='resolved'`, exceptionID).Scan(&resolution)
	if err != nil || resolution != "operator_confirmed" {
		t.Fatalf("refresh lost the historical decision: resolution=%q err=%v", resolution, err)
	}
}

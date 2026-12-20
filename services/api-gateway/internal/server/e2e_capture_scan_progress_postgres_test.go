package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"testing"

	"github.com/google/uuid"

	"edugrade-enterprise/services/api-gateway/internal/capture"
)

func TestPostgresScanProgressAndBoundedBatchSubmissions(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated PostgreSQL is not configured")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)
	e2eActivatePostgresDemoUsers(t, db, []string{"tenant_admin", "grader"})
	router := e2ePostgresRouter(db)
	admin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	grader := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	f := e2eCreateStory056AcceptanceFixture(t, db, router, admin, "scan-progress")
	batch, file := e2eCapturePaginationSource(t, db, f, "desktop scan progress", 104)
	otherBatch, otherFile := e2eCapturePaginationSource(t, db, f, "another scan batch", 1)
	base := "/api/v1/capture-batches/" + batch

	checkProgress := func(pending bool, count float64) {
		t.Helper()
		body := e2eGetJSON(t, router, base+"?view=scan-progress", admin, http.StatusOK)
		summary, ok := body["batch"].(map[string]any)
		if len(body) != 2 || !ok || summary["id"] != batch || summary["submission_count"] != count || body["has_pending_files"] != pending {
			t.Fatalf("unexpected scan progress: %+v", body)
		}
	}
	e2eExpectStatus(t, router, http.MethodGet, base+"?view=scan-progress", grader, "", http.StatusForbidden)
	checkProgress(false, 0)
	bookmarkExec(t, db, `UPDATE capture_file SET status='uploaded' WHERE id=$1`, file)
	checkProgress(true, 0)

	// 101 份答卷覆盖最大页长。第一份有两张有效页，另有已删除页、已退出记录和其他批次同答卷的补扫页。
	const firstID = "30000000-0000-4000-8000-000000000001"
	const lastID = "30000000-0000-4000-8000-000000000101"
	bookmarkExec(t, db, `WITH seeds AS (
  SELECT n, ('30000000-0000-4000-8000-'||lpad(n::text,12,'0'))::uuid AS id FROM generate_series(1,101) n
), inserted AS (
  INSERT INTO submission(id,tenant_id,exam_id,source_type,status,collected_by)
  SELECT id,$1,$2,'pdf_upload','pages_uploaded',$3 FROM seeds RETURNING id
)
INSERT INTO capture_page(tenant_id,capture_batch_id,capture_file_id,source_index,sequence_no,decoded_file_asset_id,status,submission_id)
SELECT $1,$4,$5,n,n,$6,'ready',id FROM inserted JOIN seeds USING(id)`, f.TenantID, f.ExamID, f.AdminID, batch, file, f.PaperFileAssetID)
	bookmarkExec(t, db, `INSERT INTO capture_page(tenant_id,capture_batch_id,capture_file_id,source_index,sequence_no,decoded_file_asset_id,status,submission_id,deleted_at)
VALUES($1,$2,$3,102,102,$4,'ready',$5,NULL),($1,$2,$3,103,103,$4,'deleted',$5,NULL),($1,$2,$3,104,104,$4,'ready',$5,now()),
      ($1,$6,$7,1,1,$4,'ready',$5,NULL)`, f.TenantID, batch, file, f.PaperFileAssetID, firstID, otherBatch, otherFile)
	bookmarkExec(t, db, `UPDATE capture_batch SET submission_count=101 WHERE id=$1`, batch)
	bookmarkExec(t, db, `UPDATE capture_file SET status='completed' WHERE id=$1`, file)
	bookmarkExec(t, db, `UPDATE capture_file SET status='queued' WHERE id=$1`, otherFile)
	checkProgress(false, 101)

	list := base + "/submissions"
	type response struct {
		Submissions []capture.BatchSubmission `json:"submissions"`
		NextCursor  string                    `json:"next_cursor"`
		HasMore     bool                      `json:"has_more"`
	}
	load := func(query string) response {
		t.Helper()
		res := e2eExpectStatus(t, router, http.MethodGet, list+"?"+query, admin, "", http.StatusOK)
		var body response
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	e2eExpectStatus(t, router, http.MethodGet, list, "", "", http.StatusUnauthorized)
	e2eExpectStatus(t, router, http.MethodGet, list, grader, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodGet, "/api/v1/capture-batches/"+uuid.NewString()+"/submissions", admin, "", http.StatusNotFound)
	for _, query := range []string{"limit=0", "limit=101", "cursor=invalid", "submission_id=invalid"} {
		e2eExpectStatus(t, router, http.MethodGet, list+"?"+query, admin, "", http.StatusBadRequest)
	}
	if first := load(""); len(first.Submissions) != 20 || !first.HasMore {
		t.Fatalf("unexpected default submission page: %+v", first)
	}
	first := load("limit=100")
	if len(first.Submissions) != 100 || !first.HasMore || first.NextCursor == "" || first.Submissions[0] != (capture.BatchSubmission{SubmissionID: firstID, PageCount: 2, ReadyPageCount: 2}) {
		t.Fatalf("unexpected maximum submission page: %+v", first)
	}
	cursor := url.QueryEscape(first.NextCursor)
	e2eExpectStatus(t, router, http.MethodGet, list+"?cursor="+cursor+"&submission_id="+firstID, admin, "", http.StatusBadRequest)
	last := load("limit=1&cursor=" + cursor)
	if len(last.Submissions) != 1 || last.Submissions[0].SubmissionID != lastID || last.HasMore || last.NextCursor != "" {
		t.Fatalf("unexpected last submission page: %+v", last)
	}
	if exact := load("submission_id=" + lastID); len(exact.Submissions) != 1 || exact.Submissions[0] != last.Submissions[0] || exact.HasMore {
		t.Fatalf("unexpected exact submission lookup: %+v", exact)
	}
	list = "/api/v1/capture-batches/" + otherBatch + "/submissions"
	if missing := load("submission_id=" + lastID); missing.Submissions == nil || len(missing.Submissions) != 0 {
		t.Fatalf("answer from another batch in exact lookup: %+v", missing)
	}
	t.Run("web workbench uses bounded sections", func(t *testing.T) {
		assertCaptureWorkbenchWindows(t, db, router, admin, grader, f.TenantID, batch, file, otherBatch, otherFile, f.AdminID, f.PaperFileAssetID)
	})
}

func assertCaptureWorkbenchWindows(t *testing.T, db *sql.DB, router http.Handler, admin, grader, tenant, batch, file, otherBatch, otherFile, actor, asset string) {
	t.Helper()
	const firstGroup = "50000000-0000-4000-8000-000000000001"
	const healthyGroup = "50000000-0000-4000-8000-000000000002"
	const laterGroup = "50000000-0000-4000-8000-000000000003"
	// 跨原件和批次分布同一个组号，验证组计数读完整本组且不把另一批的文件算进去。
	bookmarkExec(t, db, `UPDATE capture_file SET upload_group_id=$2,upload_group_file_count=3,upload_group_file_index=1,pages_per_student=2 WHERE id IN ($1,$3)`, file, firstGroup, otherFile)
	for _, seed := range []struct {
		group, state        string
		total, index, pages int
	}{
		{firstGroup, "failed", 3, 2, 7},
		{healthyGroup, "completed", 1, 1, 2},
		{laterGroup, "uploaded", 2, 1, 0},
	} {
		id := uuid.NewString()
		bookmarkExec(t, db, `INSERT INTO capture_file(
id,tenant_id,capture_batch_id,file_asset_id,original_name,content_type,sha256,byte_size,idempotency_key,uploaded_by,status,page_count,
upload_group_id,upload_group_file_count,upload_group_file_index,pages_per_student)
VALUES($1,$2,$3,$4,'workbench.png','image/png',repeat('c',64),1,$1::uuid::text,$5,$6,$7,$8,$9,$10,2)`,
			id, tenant, batch, asset, actor, seed.state, seed.pages, seed.group, seed.total, seed.index)
	}
	bookmarkExec(t, db, `WITH new_pages AS (
 INSERT INTO submission_page(tenant_id,submission_id,file_asset_id,page_no,status,quality_status)
 SELECT tenant_id,submission_id,$3::uuid,CASE WHEN sequence_no=102 THEN 2 ELSE 1 END,'accepted','unchecked'
 FROM capture_page WHERE tenant_id=$1 AND capture_batch_id=$2 AND sequence_no IN (1,2,102)
 RETURNING id,submission_id,page_no
)
UPDATE capture_page p SET submission_page_id=sp.id,
 status=CASE WHEN p.sequence_no=102 THEN 'needs_review' ELSE p.status END,
 page_identity=CASE p.sequence_no
   WHEN 1 THEN '{"quality_status":"passed"}'::jsonb
   WHEN 102 THEN '{"quality_status":"review","grouping_status":"incomplete_pages"}'::jsonb
   ELSE '{}'::jsonb END
FROM new_pages sp WHERE p.tenant_id=$1 AND p.capture_batch_id=$2 AND p.submission_id=sp.submission_id
  AND p.sequence_no IN (1,2,102) AND sp.page_no=CASE WHEN p.sequence_no=102 THEN 2 ELSE 1 END`, tenant, batch, asset)

	base := "/api/v1/capture-batches/" + batch
	get := func(path string) map[string]any {
		t.Helper()
		return e2eGetJSON(t, router, base+path, admin, http.StatusOK)
	}
	workbench := get("?view=workbench")
	counts, ok := workbench["quality_counts"].(map[string]any)
	if len(workbench) != 3 || !ok || workbench["has_processable_files"] != true || counts["all"] != float64(3) ||
		counts["attention"] != float64(1) || counts["passed"] != float64(1) || counts["pending"] != float64(1) {
		t.Fatalf("workbench summary returned inaccurate counters or child rows: %+v", workbench)
	}
	sub := get("/submissions?limit=1")["submissions"].([]any)[0].(map[string]any)
	if sub["page_count"] != float64(2) || sub["ready_page_count"] != float64(1) || sub["grouping_blocked"] != true {
		t.Fatalf("submission row lost readiness or grouping restrictions: %+v", sub)
	}
	files := get("/files?scope=failed&limit=1")["files"].([]any)
	if len(files) != 1 || files[0].(map[string]any)["status"] != "failed" {
		t.Fatalf("failed files must be filtered before the limit: %+v", files)
	}
	groups := get("/upload-groups?limit=1")
	group := groups["groups"].([]any)[0].(map[string]any)
	if groups["has_more"] != true || group["upload_group_id"] != firstGroup || group["registered_file_count"] != float64(2) ||
		group["expected_file_count"] != float64(3) || group["decoded_page_count"] != float64(111) || group["failed_file_count"] != float64(1) || group["incomplete_pages"] != true {
		t.Fatalf("group facts lost a source or used the other batch: %+v", groups)
	}
	more := get("/upload-groups?limit=1&cursor=" + url.QueryEscape(groups["next_cursor"].(string)))
	if more["has_more"] != false || more["groups"].([]any)[0].(map[string]any)["upload_group_id"] != laterGroup {
		t.Fatalf("group pagination included a healthy group or lost the next group: %+v", more)
	}
	page := get("/pages?scope=quality&order=sequence&limit=1")
	if page["has_more"] != true || page["pages"].([]any)[0].(map[string]any)["sequence_no"] != float64(1) {
		t.Fatalf("quality pagination did not start with the first eligible page: %+v", page)
	}
	next := get("/pages?scope=quality&order=sequence&limit=1&cursor=" + url.QueryEscape(page["next_cursor"].(string)))
	if next["pages"].([]any)[0].(map[string]any)["sequence_no"] != float64(2) {
		t.Fatalf("quality sequence cursor lost a page: %+v", next)
	}
	issues := get("/pages?scope=issues&limit=1")["pages"].([]any)
	attention := get("/pages?scope=quality&quality=attention&limit=1")["pages"].([]any)
	if len(issues) != 1 || len(attention) != 1 || issues[0].(map[string]any)["id"] != attention[0].(map[string]any)["id"] {
		t.Fatalf("quality and processing filters missed the issue page: issues=%+v attention=%+v", issues, attention)
	}
	issuePage := issues[0].(map[string]any)["id"].(string)
	e2eExpectStatus(t, router, http.MethodGet, base+"/pages?scope=quality&page_id="+issuePage+"&cursor="+page["next_cursor"].(string), admin, "", http.StatusBadRequest)
	if exact := get("/pages?scope=quality&page_id=" + issuePage)["pages"].([]any); len(exact) != 1 || exact[0].(map[string]any)["sequence_no"] != float64(102) {
		t.Fatalf("deep-linked quality page outside the first page was not reachable: %+v", exact)
	}
	boundary := e2eGetJSON(t, router, "/api/v1/capture-batches/"+otherBatch+"/pages?scope=quality&page_id="+issuePage, admin, http.StatusOK)
	if len(boundary["pages"].([]any)) != 0 {
		t.Fatalf("page selector crossed the batch boundary: %+v", boundary)
	}
	e2eExpectStatus(t, router, http.MethodGet, base+"/upload-groups", grader, "", http.StatusForbidden)
}

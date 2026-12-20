package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"edugrade-enterprise/services/api-gateway/internal/capture"
)

func TestPostgresCapturePagesCursorKeepsVisibleRowsAndScope(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("isolated PostgreSQL is not configured")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)
	e2eActivatePostgresDemoUsers(t, db, []string{"tenant_admin", "grader"})
	router := e2ePostgresRouter(db)
	adminToken := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	graderToken := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	fixture := e2eCreateStory056AcceptanceFixture(t, db, router, adminToken, "capture-pages")
	ctx := t.Context()
	batchID, fileID := e2eCapturePaginationSource(t, db, fixture, "capture page pagination", 4)
	otherBatchID, otherFileID := e2eCapturePaginationSource(t, db, fixture, "another capture batch", 1)
	addPage := func(id, batch, file, status string, source, sequence int, createdAt time.Time, retired bool) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
INSERT INTO capture_page(id,tenant_id,capture_batch_id,capture_file_id,source_index,sequence_no,decoded_file_asset_id,status,created_at,deleted_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,CASE WHEN $10::boolean THEN now() END)`,
			id, fixture.TenantID, batch, file, source, sequence, fixture.PaperFileAssetID, status, createdAt, retired); err != nil {
			t.Fatal(err)
		}
	}
	const (
		firstID  = "40000000-0000-4000-8000-000000000001"
		secondID = "40000000-0000-4000-8000-000000000002"
		thirdID  = "40000000-0000-4000-8000-000000000003"
	)
	created := time.Date(2026, 11, 26, 8, 0, 0, 0, time.UTC)
	// 这两条共享创建时间，ID 顺序与人工顺序相反。保留 deleted 状态的可恢复页，另设一条真正退出的记录。
	addPage(secondID, batchID, fileID, "deleted", 2, 2, created, false)
	addPage(firstID, batchID, fileID, "ready", 1, 3, created, false)
	addPage(thirdID, batchID, fileID, "ready", 3, 1, created.Add(time.Second), false)
	addPage(uuid.NewString(), batchID, fileID, "deleted", 4, 4, created.Add(-time.Second), true)
	addPage(uuid.NewString(), otherBatchID, otherFileID, "ready", 1, 1, created.Add(-time.Second), false)

	path := "/api/v1/capture-batches/" + batchID + "/pages"
	e2eExpectStatus(t, router, http.MethodGet, path, "", "", http.StatusUnauthorized)
	e2eExpectStatus(t, router, http.MethodGet, path, graderToken, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodGet, "/api/v1/capture-batches/"+uuid.NewString()+"/pages", adminToken, "", http.StatusNotFound)

	type pageResponse struct {
		Pages      []capture.Page `json:"pages"`
		NextCursor string         `json:"next_cursor"`
		HasMore    bool           `json:"has_more"`
	}
	load := func(cursor string) pageResponse {
		t.Helper()
		response := e2eExpectStatus(t, router, http.MethodGet, path+"?limit=1&cursor="+url.QueryEscape(cursor), adminToken, "", http.StatusOK)
		var result pageResponse
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := load("")
	if len(first.Pages) != 1 || first.Pages[0].ID != firstID || !first.HasMore || first.NextCursor == "" {
		t.Fatalf("unexpected first page: %+v", first)
	}

	// 首轮查询返回后模拟退出锚点与调整页序。下一页仍按保存的创建时间和 ID 边界继续。
	if _, err := db.ExecContext(ctx, `UPDATE capture_page SET status='deleted',deleted_at=now() WHERE id=$1`, firstID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE capture_page SET sequence_no=5 WHERE id=$1`, secondID); err != nil {
		t.Fatal(err)
	}
	second := load(first.NextCursor)
	if len(second.Pages) != 1 || second.Pages[0].ID != secondID || second.Pages[0].Status != "deleted" ||
		second.Pages[0].SequenceNo != 5 || !second.HasMore || second.NextCursor == "" {
		t.Fatalf("cursor did not continue from retired anchor: %+v", second)
	}
	third := load(second.NextCursor)
	if len(third.Pages) != 1 || third.Pages[0].ID != thirdID || third.HasMore || third.NextCursor != "" {
		t.Fatalf("unexpected final page: %+v", third)
	}

	// 文件使用同一批次守卫与稳定顺序，另一个批次的原件不参与翻页。
	const nextFile = "ffffffff-ffff-4fff-8fff-ffffffffffff"
	bookmarkExec(t, db, "UPDATE capture_file SET created_at=$2 WHERE id=$1::uuid", fileID, created)
	bookmarkExec(t, db, `
INSERT INTO capture_file(id,tenant_id,capture_batch_id,file_asset_id,original_name,content_type,sha256,byte_size,status,idempotency_key,uploaded_by,created_at)
VALUES($1,$2,$3,$4,'second.pdf','application/pdf',repeat('b',64),1,'uploaded','files-pagination-second',$5,$6)
`, nextFile, fixture.TenantID, batchID, fixture.PaperFileAssetID, fixture.AdminID, created)
	filesRoute := "/api/v1/capture-batches/" + batchID + "/files?limit=1"
	e2eExpectStatus(t, router, http.MethodGet, filesRoute, graderToken, "", http.StatusForbidden)
	type fileResponse struct {
		Files      []capture.File `json:"files"`
		NextCursor string         `json:"next_cursor"`
		HasMore    bool           `json:"has_more"`
	}
	loadFiles := func(cursor string) fileResponse {
		t.Helper()
		response := e2eExpectStatus(t, router, http.MethodGet, filesRoute+"&cursor="+url.QueryEscape(cursor), adminToken, "", http.StatusOK)
		var result fileResponse
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	initialFile := loadFiles("")
	if len(initialFile.Files) != 1 || initialFile.Files[0].ID != fileID || !initialFile.HasMore || initialFile.NextCursor == "" {
		t.Fatalf("unexpected first file page: %+v", initialFile)
	}
	lastFile := loadFiles(initialFile.NextCursor)
	if len(lastFile.Files) != 1 || lastFile.Files[0].ID != nextFile || lastFile.HasMore || lastFile.NextCursor != "" {
		t.Fatalf("unexpected final file page: %+v", lastFile)
	}
}

func e2eCapturePaginationSource(t *testing.T, db *sql.DB, fixture story056AcceptanceFixture, name string, pageCount int) (batchID, fileID string) {
	t.Helper()
	ctx := t.Context()
	batch, err := capture.NewPostgresStore(db).CreateBatch(ctx, fixture.TenantID, fixture.ExamID, fixture.AdminID, capture.CreateBatchInput{
		Name: name, SourceType: "web_upload",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `
INSERT INTO capture_file(tenant_id,capture_batch_id,file_asset_id,original_name,content_type,sha256,byte_size,page_count,status,idempotency_key,uploaded_by)
VALUES($1,$2,$3,'synthetic.pdf','application/pdf',repeat('a',64),1,$4,'completed',gen_random_uuid()::text,$5)
RETURNING id::text`, fixture.TenantID, batch.ID, fixture.PaperFileAssetID, pageCount, fixture.AdminID).Scan(&fileID); err != nil {
		t.Fatal(err)
	}
	return batch.ID, fileID
}

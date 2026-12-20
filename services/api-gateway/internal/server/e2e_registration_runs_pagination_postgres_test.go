package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

func TestPostgresRegistrationRunsCursorKeepsHistoryAndScope(t *testing.T) {
	db, router, adminToken, fixture, answers, _ := repairFixture(t)
	graderToken := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	ctx := t.Context()
	batchID, fileID := e2eCapturePaginationSource(t, db, fixture, "registration history pagination", 2)
	addCapturePage := func(answer repairAnswer, sourceIndex int) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx, `
INSERT INTO capture_page(tenant_id,capture_batch_id,capture_file_id,source_index,submission_id,submission_page_id,assigned_page_no,sequence_no,decoded_file_asset_id,status)
VALUES($1,$2,$3,$4,$5,$6,1,$4,$7,'ready') RETURNING id::text`,
			fixture.TenantID, batchID, fileID, sourceIndex, answer.submission, answer.page, fixture.PaperFileAssetID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	targetPage := addCapturePage(answers[0], 1)
	otherPage := addCapturePage(answers[1], 2)
	addRun := func(id, capturePageID, submissionPageID, status string, createdAt time.Time, retired bool) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
INSERT INTO page_registration_run(id,tenant_id,capture_page_id,submission_page_id,source_file_asset_id,source_sha256,template_id,
 template_content_hash,page_no,processing_status,profile_version,created_at,deleted_at)
VALUES($1,$2,$3,$4,$5,repeat('a',64),$6,$7,1,$8,'pagination-fixture-v1',$9,CASE WHEN $10::boolean THEN now() END)`,
			id, fixture.TenantID, capturePageID, submissionPageID, fixture.PaperFileAssetID,
			fixture.TemplateID, fixture.TemplateContentHash, status, createdAt, retired); err != nil {
			t.Fatal(err)
		}
	}
	const (
		firstID  = "40000000-0000-4000-8000-000000000003"
		secondID = "40000000-0000-4000-8000-000000000002"
		thirdID  = "40000000-0000-4000-8000-000000000001"
	)
	created := time.Date(2026, 11, 26, 8, 1, 0, 483257000, time.UTC)
	// 两次运行同一时刻创建，由 ID 划分续页。可查阅的失效运行与已退出记录采用不同状态。
	addRun(secondID, targetPage, answers[0].page, "invalidated", created, false)
	addRun(firstID, targetPage, answers[0].page, "completed", created, false)
	addRun(thirdID, targetPage, answers[0].page, "terminal_error", created.Add(-time.Second), false)
	addRun(uuid.NewString(), targetPage, answers[0].page, "completed", created.Add(time.Second), true)
	addRun(uuid.NewString(), otherPage, answers[1].page, "completed", created.Add(time.Second), false)

	path := "/api/v1/submission-pages/" + answers[0].page + "/registration-runs"
	e2eExpectStatus(t, router, http.MethodGet, path, "", "", http.StatusUnauthorized)
	e2eExpectStatus(t, router, http.MethodGet, path, graderToken, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodGet, path+"?limit=501", adminToken, "", http.StatusBadRequest)
	e2eExpectStatus(t, router, http.MethodGet, path+"?cursor=bad-token", adminToken, "", http.StatusBadRequest)

	type pageResponse struct {
		Runs       []capture.RegistrationRun `json:"runs"`
		NextCursor string                    `json:"next_cursor"`
		HasMore    bool                      `json:"has_more"`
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
	if len(first.Runs) != 1 || first.Runs[0].ID != firstID || first.Runs[0].TemplateID != fixture.TemplateID ||
		first.Runs[0].GuardReport == nil || !first.HasMore || first.NextCursor == "" {
		t.Fatalf("unexpected first registration page: %+v", first)
	}
	// 首次读取后让游标对应的运行退出列表，验证后续仍可按原边界查阅历史。
	if _, err := db.ExecContext(ctx, `UPDATE page_registration_run SET deleted_at=now() WHERE tenant_id=$1 AND id=$2`, fixture.TenantID, firstID); err != nil {
		t.Fatal(err)
	}
	second := load(first.NextCursor)
	if len(second.Runs) != 1 || second.Runs[0].ID != secondID || second.Runs[0].ProcessingStatus != "invalidated" ||
		!second.HasMore || second.NextCursor == "" {
		t.Fatalf("same-time history lost after cursor: %+v", second)
	}
	third := load(second.NextCursor)
	if len(third.Runs) != 1 || third.Runs[0].ID != thirdID || third.HasMore || third.NextCursor != "" {
		t.Fatalf("unexpected final registration page: %+v", third)
	}
	otherTenant, err := capture.NewPostgresStore(db).ListRegistrationRuns(ctx, uuid.NewString(), answers[0].page, pagination.Cursor{}, 2)
	if err != nil || len(otherTenant) != 0 {
		t.Fatalf("another tenant found registration history: %+v, %v", otherTenant, err)
	}
}

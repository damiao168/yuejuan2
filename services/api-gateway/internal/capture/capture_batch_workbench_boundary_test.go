package capture

import (
	"net/http"
	"net/url"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

func TestCaptureScanProgressDistinguishesPendingFilesFromRetryableWork(t *testing.T) {
	store := NewMemoryStore()
	batch, err := store.CreateBatch(t.Context(), "tenant", "exam", "operator", CreateBatchInput{Name: "Scanner import", SourceType: "scanner_upload"})
	if err != nil {
		t.Fatal(err)
	}
	audit := &collectionAuditRecorder{}
	handler := NewHandler(store, nil, nil, nil, audit)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/capture-batches/{id}", handler.GetBatch)
	mux.HandleFunc("POST /api/v1/capture-batches/{id}/process", handler.ProcessBatch)
	mux.HandleFunc("POST /api/v1/capture-batches/{id}/cancel", handler.CancelBatch)
	mux.HandleFunc("POST /api/v1/capture-batches/{id}/reopen", handler.ReopenBatch)
	path := "/api/v1/capture-batches/" + batch.ID

	checkProgress := func(pending, processable bool, pages int, status string) {
		t.Helper()
		progress := captureWorkflowJSON[BatchScanProgress](t, captureWorkflowRequest(t, mux, "GET", path+"?view=scan-progress", "", nil, nil), http.StatusOK)
		workbench := captureWorkflowJSON[BatchWorkbench](t, captureWorkflowRequest(t, mux, "GET", path+"?view=workbench", "", nil, nil), http.StatusOK)
		if progress.HasPendingFiles != pending || workbench.HasProcessableFiles != processable ||
			progress.Batch.PageCount != pages || progress.Batch.Status != status || progress.Batch.Revision != workbench.Batch.Revision {
			t.Fatalf("unexpected batch progress: %+v, workbench: %+v", progress, workbench)
		}
	}
	checkProgress(false, false, 0, "draft")

	input := RegisterFileInput{FileAssetID: "source", IdempotencyKey: "scan-once"}
	asset := FileAssetSnapshot{ID: input.FileAssetID, SizeBytes: 10, SHA256: "scan"}
	file, err := store.RegisterFile(t.Context(), "tenant", batch.ID, "operator", input, asset)
	if err != nil {
		t.Fatal(err)
	}
	checkProgress(true, true, 0, "uploading")
	type batchResponse struct{ Batch Batch }
	captureWorkflowJSON[batchResponse](t, captureWorkflowRequest(t, mux, "POST", path+"/process", "", nil, nil), http.StatusOK)
	checkProgress(true, false, 0, "processing")
	if _, err := store.ApplyFileFailure(t.Context(), "tenant", file.ID, "decode_failed", false); err != nil {
		t.Fatal(err)
	}
	// 终止失败后扫描站可停止轮询，但工作台仍应允许重试原件。
	checkProgress(false, true, 0, "needs_review")
	captureWorkflowJSON[batchResponse](t, captureWorkflowRequest(t, mux, "POST", path+"/process", "", nil, nil), http.StatusOK)
	if _, err := store.ApplyFileResult(t.Context(), "tenant", file.ID, []DecodedPageInput{{SourceIndex: 1, FileAssetID: "decoded"}}); err != nil {
		t.Fatal(err)
	}
	checkProgress(false, false, 1, "matching")

	// 取消响应丢失时，同一命令要返回原结果。重开后也要保留已消费的上传键，避免原件复活。
	cancelled := captureWorkflowJSON[batchResponse](t, captureWorkflowRequest(t, mux, "POST", path+"/cancel", `{"reason":" resend scan "}`, nil, nil), http.StatusOK).Batch
	replayed := captureWorkflowJSON[batchResponse](t, captureWorkflowRequest(t, mux, "POST", path+"/cancel", `{"reason":"resend scan"}`, nil, nil), http.StatusOK).Batch
	if cancelled.FileCount != 0 || cancelled.PageCount != 0 || cancelled.Status != "cancelled" || replayed.Revision != cancelled.Revision {
		t.Fatalf("cancellation left material or replay advanced revision: %+v, %+v", cancelled, replayed)
	}
	requireCaptureWorkflowError(t, captureWorkflowRequest(t, mux, "POST", path+"/cancel", `{"reason":"different cancellation"}`, nil, nil), http.StatusConflict, "capture_revision_conflict")
	if len(audit.events) != 3 || audit.events[2].Action != "capture_batch.cancelled" || audit.events[2].Reason != "resend scan" {
		t.Fatalf("unexpected successful cancellation audit: %+v", audit.events)
	}
	captureWorkflowJSON[batchResponse](t, captureWorkflowRequest(t, mux, "POST", path+"/reopen", `{"reason":"scan again"}`, nil, nil), http.StatusOK)
	if _, err := store.RegisterFile(t.Context(), "tenant", batch.ID, "operator", input, asset); err != ErrConflict {
		t.Fatalf("reopen accepted consumed upload key: %v", err)
	}
	checkProgress(false, false, 0, "draft")
	detail := captureWorkflowJSON[BatchDetail](t, captureWorkflowRequest(t, mux, "GET", path, "", nil, nil), http.StatusOK)
	if len(detail.Files) != 0 || len(detail.Pages) != 0 || len(detail.ProcessingSummaries) != 0 {
		t.Fatalf("reopened batch exposes cancelled material: %+v", detail)
	}
	for _, view := range []string{"scan-progress", "workbench"} {
		requireCaptureWorkflowError(t, captureWorkflowRequest(t, mux, "GET", "/api/v1/capture-batches/missing?view="+view, "", nil, nil), http.StatusNotFound, "capture_not_found")
	}
}

func TestCaptureWorkbenchUsesWholeBatchQualityAndSubmissionCounts(t *testing.T) {
	const batchID = "batch"
	const shared = "00000000-0000-0000-0000-000000000001"
	const pending = "00000000-0000-0000-0000-000000000002"
	const foreign = "00000000-0000-0000-0000-000000000003"
	store := NewMemoryStore()
	store.batches[batchID] = Batch{ID: batchID, TenantID: "tenant"}

	// 补扫页可以和原批次共用答卷。投影只数所选批次有效页，质检还要求页面已关联质检对象。
	for _, page := range []Page{
		{ID: "ready", TenantID: "tenant", CaptureBatchID: batchID, SubmissionID: shared, SubmissionPageID: "quality-ready", Status: "ready", SequenceNo: 1, PageIdentity: map[string]any{"quality_status": "passed"}},
		{ID: "review", TenantID: "tenant", CaptureBatchID: batchID, SubmissionID: shared, SubmissionPageID: "quality-review", Status: "needs_review", SequenceNo: 2, PageIdentity: map[string]any{"quality_status": "review", "grouping_status": "incomplete_pages"}},
		{ID: "pending", TenantID: "tenant", CaptureBatchID: batchID, SubmissionID: pending, SubmissionPageID: "quality-pending", Status: "quality_checking", SequenceNo: 3},
		{ID: "retired", TenantID: "tenant", CaptureBatchID: batchID, SubmissionID: shared, SubmissionPageID: "quality-retired", Status: "deleted", SequenceNo: 4, PageIdentity: map[string]any{"quality_status": "failed"}},
		{ID: "decoded", TenantID: "tenant", CaptureBatchID: batchID, Status: "decoded", SequenceNo: 5},
		{ID: "supplement", TenantID: "tenant", CaptureBatchID: "another-batch", SubmissionID: shared, SubmissionPageID: "quality-supplement", Status: "ready"},
		{ID: "foreign", TenantID: "different-tenant", CaptureBatchID: "foreign-batch", SubmissionID: foreign, SubmissionPageID: "quality-foreign", Status: "ready"},
	} {
		store.pages[page.ID] = page
	}
	handler := NewHandler(store, nil, nil, nil, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/capture-batches/{id}", handler.GetBatch)
	mux.HandleFunc("GET /api/v1/capture-batches/{id}/submissions", handler.ListBatchSubmissions)
	mux.HandleFunc("GET /api/v1/capture-batches/{id}/pages", handler.ListPages)
	const path = "/api/v1/capture-batches/batch"
	view := captureWorkflowJSON[BatchWorkbench](t, captureWorkflowRequest(t, mux, "GET", path+"?view=workbench", "", nil, nil), http.StatusOK)
	if want := (BatchQualityCounts{All: 3, Passed: 1, Attention: 1, Pending: 1}); view.QualityCounts != want {
		t.Fatalf("quality counts = %+v, want %+v", view.QualityCounts, want)
	}
	for _, test := range []struct{ query, pageID string }{
		{"scope=quality&quality=attention", "review"},
		{"scope=quality&quality=passed", "ready"},
		{"scope=quality&quality=pending", "pending"},
		{"scope=issues", "review"},
	} {
		listed := captureWorkflowJSON[struct{ Pages []Page }](t, captureWorkflowRequest(t, mux, "GET", path+"/pages?"+test.query, "", nil, nil), http.StatusOK)
		if len(listed.Pages) != 1 || listed.Pages[0].ID != test.pageID {
			t.Fatalf("%s projected %+v, want %s", test.query, listed.Pages, test.pageID)
		}
	}
	type submissionsResponse struct {
		Submissions []BatchSubmission
		HasMore     bool   `json:"has_more"`
		NextCursor  string `json:"next_cursor"`
	}
	first := captureWorkflowJSON[submissionsResponse](t, captureWorkflowRequest(t, mux, "GET", path+"/submissions?limit=1", "", nil, nil), http.StatusOK)
	want := BatchSubmission{SubmissionID: shared, PageCount: 2, ReadyPageCount: 1, GroupingBlocked: true}
	if len(first.Submissions) != 1 || first.Submissions[0] != want || !first.HasMore || first.NextCursor == "" {
		t.Fatalf("first page split or miscounted the submission: %+v", first)
	}
	cursor := "cursor=" + url.QueryEscape(first.NextCursor)
	next := captureWorkflowJSON[submissionsResponse](t, captureWorkflowRequest(t, mux, "GET", path+"/submissions?limit=1&"+cursor, "", nil, nil), http.StatusOK)
	if len(next.Submissions) != 1 || next.Submissions[0] != (BatchSubmission{SubmissionID: pending, PageCount: 1}) || next.HasMore || next.NextCursor != "" {
		t.Fatalf("cursor did not return the sole remaining submission: %+v", next)
	}
	for _, test := range []struct {
		id   string
		want []BatchSubmission
	}{{shared, []BatchSubmission{want}}, {foreign, nil}} {
		exact := captureWorkflowJSON[submissionsResponse](t, captureWorkflowRequest(t, mux, "GET", path+"/submissions?submission_id="+test.id, "", nil, nil), http.StatusOK)
		if len(exact.Submissions) != len(test.want) || len(test.want) > 0 && exact.Submissions[0] != test.want[0] {
			t.Fatalf("exact selection %s returned %+v, want %+v", test.id, exact, test.want)
		}
	}
	requireCaptureWorkflowError(t, captureWorkflowRequest(t, mux, "GET", path+"/submissions?submission_id="+shared+"&"+cursor, "", nil, nil), http.StatusBadRequest, "invalid_pagination")
	requireCaptureWorkflowError(t, captureWorkflowRequest(t, mux, "GET", path+"/pages?scope=active&quality=passed", "", nil, nil), http.StatusBadRequest, "invalid_pagination")
}

func TestCaptureUploadGroupHTTPPaginatesWholeGroupsAndKeepsOnlyBlockers(t *testing.T) {
	const waiting = "00000000-0000-0000-0000-000000000001"
	const incomplete = "00000000-0000-0000-0000-000000000002"
	const complete = "00000000-0000-0000-0000-000000000003"
	store := NewMemoryStore()
	batch, err := store.CreateBatch(t.Context(), "tenant", "exam", "operator", CreateBatchInput{Name: "Upload group import", SourceType: "web_upload"})
	if err != nil {
		t.Fatal(err)
	}
	register := func(group, hash string, count, index int) File {
		t.Helper()
		id := group + "-" + hash
		file, err := store.RegisterFile(t.Context(), "tenant", batch.ID, "operator", RegisterFileInput{
			FileAssetID: id, IdempotencyKey: id, UploadGroupID: group, UploadGroupFileCount: count, UploadGroupFileIndex: index, PagesPerStudent: 2,
		}, FileAssetSnapshot{ID: id, SizeBytes: 10, SHA256: hash})
		if err != nil {
			t.Fatal(err)
		}
		return file
	}
	finished := register(complete, "complete", 1, 1)
	partial := register(incomplete, "incomplete", 1, 1)
	failed := register(waiting, "failed", 3, 1)
	duplicate := register(waiting, "complete", 3, 2)
	accepted := register(waiting, "accepted", 3, 3)
	if duplicate.Status != "duplicate" {
		t.Fatalf("duplicate input was registered as %+v", duplicate)
	}
	if _, err := store.QueueBatch(t.Context(), "tenant", batch.ID, "operator"); err != nil {
		t.Fatal(err)
	}
	for _, result := range []struct {
		file  File
		pages []DecodedPageInput
	}{
		{finished, []DecodedPageInput{{SourceIndex: 1, FileAssetID: "front"}, {SourceIndex: 2, FileAssetID: "back"}}},
		{partial, []DecodedPageInput{{SourceIndex: 1, FileAssetID: "partial"}}},
		{accepted, []DecodedPageInput{{SourceIndex: 1, FileAssetID: "accepted"}}},
	} {
		if _, err := store.ApplyFileResult(t.Context(), "tenant", result.file.ID, result.pages); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.ApplyFileFailure(t.Context(), "tenant", failed.ID, "decode_failed", false); err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(store, nil, nil, nil, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/capture-batches/{id}/upload-groups", handler.ListBatchUploadGroups)
	path := "/api/v1/capture-batches/" + batch.ID + "/upload-groups"
	type groupsResponse struct {
		Groups     []BatchUploadGroup
		HasMore    bool   `json:"has_more"`
		NextCursor string `json:"next_cursor"`
	}
	// limit=1 限制上传组数。同组的成功、失败和重复文件仍要一起计数，完整组则从待处理列表移除。
	first := captureWorkflowJSON[groupsResponse](t, captureWorkflowRequest(t, mux, "GET", path+"?limit=1", "", nil, nil), http.StatusOK)
	want := BatchUploadGroup{UploadGroupID: waiting, ExpectedFileCount: 3, RegisteredFileCount: 3, PagesPerStudent: 2, DecodedPageCount: 1, FailedFileCount: 1, DuplicateFileCount: 1, WaitingFiles: true}
	if len(first.Groups) != 1 || first.Groups[0] != want || !first.HasMore || first.NextCursor == "" {
		t.Fatalf("first group was truncated or miscounted: %+v", first)
	}
	next := captureWorkflowJSON[groupsResponse](t, captureWorkflowRequest(t, mux, "GET", path+"?limit=1&cursor="+url.QueryEscape(first.NextCursor), "", nil, nil), http.StatusOK)
	want = BatchUploadGroup{UploadGroupID: incomplete, ExpectedFileCount: 1, RegisteredFileCount: 1, PagesPerStudent: 2, DecodedPageCount: 1, IncompletePages: true}
	if len(next.Groups) != 1 || next.Groups[0] != want || next.HasMore || next.NextCursor != "" {
		t.Fatalf("next page lost the incomplete group or included the complete group: %+v", next)
	}
	requireCaptureWorkflowError(t, captureWorkflowRequest(t, mux, "GET", path+"?cursor="+url.QueryEscape(pagination.EncodeParts("invalid-group")), "", nil, nil), http.StatusBadRequest, "invalid_pagination")
}

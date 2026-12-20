package capture

import (
	"context"
	"net/http"
	"sort"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

type BatchQualityCounts struct {
	All       int `json:"all"`
	Attention int `json:"attention"`
	Passed    int `json:"passed"`
	Pending   int `json:"pending"`
}

type BatchWorkbench struct {
	Batch               Batch              `json:"batch"`
	HasProcessableFiles bool               `json:"has_processable_files"`
	QualityCounts       BatchQualityCounts `json:"quality_counts"`
}

type BatchUploadGroup struct {
	UploadGroupID       string `json:"upload_group_id"`
	ExpectedFileCount   int    `json:"expected_file_count"`
	RegisteredFileCount int    `json:"registered_file_count"`
	PagesPerStudent     int    `json:"pages_per_student"`
	DecodedPageCount    int    `json:"decoded_page_count"`
	FailedFileCount     int    `json:"failed_file_count"`
	DuplicateFileCount  int    `json:"duplicate_file_count"`
	WaitingFiles        bool   `json:"waiting_files"`
	IncompletePages     bool   `json:"incomplete_pages"`
	IdentityConflict    bool   `json:"identity_conflict"`
}

func (h *Handler) ListBatchUploadGroups(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit, err := pagination.Limit(query.Get("limit"), batchSubmissionDefaultLimit, batchSubmissionMaxLimit)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "limit must be between 1 and 100")
		return
	}
	parts, err := pagination.DecodeParts(query.Get("cursor"), 1)
	var afterID string
	if err == nil && len(parts) != 0 {
		afterID, err = optionalCaptureUUID(parts[0])
	}
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "cursor is invalid")
		return
	}

	groups, err := h.store.ListBatchUploadGroups(r.Context(), mustUser(r).TenantID, r.PathValue("id"), afterID, limit+1)
	if err != nil {
		writeError(w, r, err)
		return
	}
	hasMore, nextCursor := len(groups) > limit, ""
	if hasMore {
		groups = groups[:limit]
		nextCursor = pagination.EncodeParts(groups[limit-1].UploadGroupID)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"groups": groups, "next_cursor": nextCursor, "has_more": hasMore})
}

// GetBatchWorkbench 在同一查询快照取全批计数，避免分页后用当前页推断其它页或原件状态。
func (s *PostgresStore) GetBatchWorkbench(ctx context.Context, tenantID, batchID string) (BatchWorkbench, error) {
	var result BatchWorkbench
	var err error
	counts := &result.QualityCounts
	result.Batch, err = scanBatch(s.db.QueryRowContext(ctx, `
WITH page_quality AS (
 SELECT `+captureQualityCategory+` AS category FROM capture_page
 WHERE tenant_id=$1 AND capture_batch_id=$2::uuid AND deleted_at IS NULL
   AND status<>'deleted' AND submission_page_id IS NOT NULL
), quality_counts AS (
 SELECT count(*) AS quality_all, count(*) FILTER (WHERE category='attention') AS quality_attention,
        count(*) FILTER (WHERE category='passed') AS quality_passed,
        count(*) FILTER (WHERE category='pending') AS quality_pending
 FROM page_quality
)
SELECT `+batchColumns+`, EXISTS(
 SELECT 1 FROM capture_file WHERE tenant_id=$1 AND capture_batch_id=$2::uuid
   AND deleted_at IS NULL AND status IN ('uploaded','failed')
), quality_all, quality_attention, quality_passed, quality_pending
FROM capture_batch CROSS JOIN quality_counts
WHERE tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL`, tenantID, batchID),
		&result.HasProcessableFiles, &counts.All, &counts.Attention, &counts.Passed, &counts.Pending)
	return result, err
}

// ListBatchUploadGroups 先计算整个上传组，再筛选需要关注的组。不能按文件分页截断组的文件或页面。
func (s *PostgresStore) ListBatchUploadGroups(ctx context.Context, tenantID, batchID, afterID string, requestedLimit int) ([]BatchUploadGroup, error) {
	limit := min(max(requestedLimit, 1), batchSubmissionMaxLimit+1)
	args := []any{tenantID, batchID, limit}
	cursor := ""
	if afterID != "" {
		cursor = ` AND upload_group_id>$4::uuid`
		args = append(args, afterID)
	}
	rows, err := s.db.QueryContext(ctx, `
WITH grouped_files AS (
 SELECT id,upload_group_id,upload_group_file_count,pages_per_student,status,page_count
 FROM capture_file
 WHERE tenant_id=$1 AND capture_batch_id=$2::uuid AND upload_group_id IS NOT NULL
   AND deleted_at IS NULL`+cursor+`
), file_counts AS (
 SELECT upload_group_id,max(upload_group_file_count) AS expected,count(*) AS registered,min(pages_per_student) AS pages_per_student,
        sum(page_count) AS decoded,count(*) FILTER (WHERE status='failed') AS failed,
        count(*) FILTER (WHERE status='duplicate') AS duplicate,bool_or(status<>'completed') AS awaiting
 FROM grouped_files GROUP BY upload_group_id
), page_flags AS (
 SELECT f.upload_group_id,
        bool_or(p.page_identity->>'grouping_status'='waiting_files') AS awaiting,
        bool_or(p.page_identity->>'grouping_status'='incomplete_pages') AS incomplete,
        bool_or(p.page_identity->>'grouping_status'='identity_conflict') AS identity_conflict
 FROM grouped_files f JOIN capture_page p ON p.tenant_id=$1 AND p.capture_batch_id=$2::uuid AND p.capture_file_id=f.id
 WHERE p.deleted_at IS NULL AND p.status<>'deleted'
 GROUP BY f.upload_group_id
)
SELECT f.upload_group_id::text,f.expected,f.registered,f.pages_per_student,f.decoded,f.failed,f.duplicate,
       (f.awaiting OR COALESCE(p.awaiting,false)),COALESCE(p.incomplete,false),COALESCE(p.identity_conflict,false)
FROM file_counts f LEFT JOIN page_flags p USING (upload_group_id)
WHERE f.registered<f.expected OR f.failed>0 OR f.duplicate>0 OR f.awaiting OR p.awaiting OR p.incomplete OR p.identity_conflict
ORDER BY f.upload_group_id LIMIT $3`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []BatchUploadGroup{}
	for rows.Next() {
		var g BatchUploadGroup
		if err := rows.Scan(&g.UploadGroupID, &g.ExpectedFileCount, &g.RegisteredFileCount, &g.PagesPerStudent, &g.DecodedPageCount,
			&g.FailedFileCount, &g.DuplicateFileCount, &g.WaitingFiles, &g.IncompletePages, &g.IdentityConflict); err != nil {
			return nil, err
		}
		groups = append(groups, g)
	}
	return groups, rows.Err()
}

func (s *MemoryStore) GetBatchWorkbench(_ context.Context, tenantID, batchID string) (BatchWorkbench, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	batch, ok := s.batches[batchID]
	if !ok || batch.TenantID != tenantID {
		return BatchWorkbench{}, ErrNotFound
	}
	result := BatchWorkbench{Batch: batch}
	for _, file := range s.files {
		if file.TenantID == tenantID && file.CaptureBatchID == batchID && (file.Status == "uploaded" || file.Status == "failed") {
			result.HasProcessableFiles = true
			break
		}
	}
	for _, page := range s.pages {
		if page.TenantID != tenantID || page.CaptureBatchID != batchID || page.Status == "deleted" || page.SubmissionPageID == "" {
			continue
		}
		result.QualityCounts.All++
		switch pageQualityCategory(page) {
		case "attention":
			result.QualityCounts.Attention++
		case "passed":
			result.QualityCounts.Passed++
		default:
			result.QualityCounts.Pending++
		}
	}
	return result, nil
}

func (s *MemoryStore) ListBatchUploadGroups(_ context.Context, tenantID, batchID, afterID string, requestedLimit int) ([]BatchUploadGroup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	groups := map[string]BatchUploadGroup{}
	fileGroups := map[string]string{}
	for _, file := range s.files {
		if file.TenantID != tenantID || file.CaptureBatchID != batchID || file.UploadGroupID == "" || file.UploadGroupID <= afterID || file.Status == memoryExcludedFile {
			continue
		}
		g := groups[file.UploadGroupID]
		g.UploadGroupID = file.UploadGroupID
		g.ExpectedFileCount = max(g.ExpectedFileCount, file.UploadGroupFileCount)
		g.RegisteredFileCount++
		if g.RegisteredFileCount == 1 || file.PagesPerStudent < g.PagesPerStudent {
			g.PagesPerStudent = file.PagesPerStudent
		}
		g.DecodedPageCount += file.PageCount
		g.WaitingFiles = g.WaitingFiles || file.Status != "completed"
		if file.Status == "failed" {
			g.FailedFileCount++
		}
		if file.Status == "duplicate" {
			g.DuplicateFileCount++
		}
		groups[file.UploadGroupID] = g
		fileGroups[file.ID] = g.UploadGroupID
	}
	for _, page := range s.pages {
		groupID, ok := fileGroups[page.CaptureFileID]
		if !ok || page.TenantID != tenantID || page.CaptureBatchID != batchID || page.Status == "deleted" {
			continue
		}
		g := groups[groupID]
		switch page.PageIdentity["grouping_status"] {
		case "waiting_files":
			g.WaitingFiles = true
		case "incomplete_pages":
			g.IncompletePages = true
		case "identity_conflict":
			g.IdentityConflict = true
		}
		groups[groupID] = g
	}
	out := []BatchUploadGroup{}
	for _, g := range groups {
		if g.RegisteredFileCount < g.ExpectedFileCount || g.WaitingFiles || g.IncompletePages || g.IdentityConflict {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UploadGroupID < out[j].UploadGroupID })
	return out[:min(len(out), min(max(requestedLimit, 1), batchSubmissionMaxLimit+1))], nil
}

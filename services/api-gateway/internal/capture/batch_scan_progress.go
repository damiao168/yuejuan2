package capture

import (
	"context"
	"net/http"
	"sort"

	"github.com/google/uuid"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

const (
	batchSubmissionDefaultLimit = 20
	batchSubmissionMaxLimit     = 100
)

type BatchSubmission struct {
	SubmissionID    string `json:"submission_id"`
	PageCount       int    `json:"page_count"`
	ReadyPageCount  int    `json:"ready_page_count"`
	GroupingBlocked bool   `json:"grouping_blocked"`
}

type BatchScanProgress struct {
	Batch           Batch `json:"batch"`
	HasPendingFiles bool  `json:"has_pending_files"`
}

type BatchSubmissionFilter struct {
	Limit        int
	AfterID      string
	SubmissionID string
}

func (h *Handler) ListBatchSubmissions(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit, err := pagination.Limit(query.Get("limit"), batchSubmissionDefaultLimit, batchSubmissionMaxLimit)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "limit must be between 1 and 100")
		return
	}
	parts, err := pagination.DecodeParts(query.Get("cursor"), 1)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "cursor is invalid")
		return
	}
	filter := BatchSubmissionFilter{Limit: limit + 1}
	if len(parts) != 0 {
		id, err := uuid.Parse(parts[0])
		if err != nil {
			httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "cursor is invalid")
			return
		}
		filter.AfterID = id.String()
	}
	// 手填答卷 ID 按同一个批次筛选，避免用其他批次的答卷触发扫描站质检。
	if exact := query.Get("submission_id"); exact != "" {
		id, err := uuid.Parse(exact)
		if err != nil || filter.AfterID != "" {
			httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "submission_id must be a UUID and cannot be combined with cursor")
			return
		}
		filter.SubmissionID = id.String()
	}
	items, err := h.store.ListBatchSubmissions(r.Context(), mustUser(r).TenantID, r.PathValue("id"), filter)
	if err != nil {
		writeError(w, r, err)
		return
	}
	hasMore, nextCursor := len(items) > limit, ""
	if hasMore {
		items = items[:limit]
		nextCursor = pagination.EncodeParts(items[limit-1].SubmissionID)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"submissions": items, "next_cursor": nextCursor, "has_more": hasMore})
}

// GetBatchScanProgress 用同一快照读取计数和原件状态。最后一个原件拆页时，旧计数配上新的完成状态会使扫描站提前停止轮询。
func (s *PostgresStore) GetBatchScanProgress(ctx context.Context, tenantID, batchID string) (BatchScanProgress, error) {
	var progress BatchScanProgress
	var err error
	progress.Batch, err = scanBatch(s.db.QueryRowContext(ctx, `SELECT `+batchColumns+`, EXISTS(
    SELECT 1 FROM capture_file WHERE tenant_id=$1 AND capture_batch_id=$2::uuid
    AND deleted_at IS NULL AND status IN ('uploaded','queued','processing'))
FROM capture_batch WHERE tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL`, tenantID, batchID), &progress.HasPendingFiles)
	return progress, err
}

// ListBatchSubmissions 只统计当前批次中有效页，避免跨批次补扫导致当前批次显示其它批次的页数。
func (s *PostgresStore) ListBatchSubmissions(ctx context.Context, tenantID, batchID string, filter BatchSubmissionFilter) ([]BatchSubmission, error) {
	limit := min(max(filter.Limit, 1), batchSubmissionMaxLimit+1)
	args := []any{tenantID, batchID, limit}
	query := `SELECT submission_id::text,count(*)::int,count(*) FILTER (WHERE status='ready')::int,
bool_or(COALESCE(page_identity->>'grouping_status','') NOT IN ('','complete')) FROM capture_page
WHERE tenant_id=$1 AND capture_batch_id=$2::uuid AND deleted_at IS NULL AND status<>'deleted' AND submission_id IS NOT NULL`
	if filter.SubmissionID != "" {
		query += ` AND submission_id=$4::uuid`
		args = append(args, filter.SubmissionID)
	} else if filter.AfterID != "" {
		query += ` AND submission_id>$4::uuid`
		args = append(args, filter.AfterID)
	}
	rows, err := s.db.QueryContext(ctx, query+` GROUP BY submission_id ORDER BY capture_page.submission_id LIMIT $3`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []BatchSubmission{}
	for rows.Next() {
		var item BatchSubmission
		if err := rows.Scan(&item.SubmissionID, &item.PageCount, &item.ReadyPageCount, &item.GroupingBlocked); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *MemoryStore) GetBatchScanProgress(_ context.Context, tenantID, batchID string) (BatchScanProgress, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	batch, ok := s.batches[batchID]
	if !ok || batch.TenantID != tenantID {
		return BatchScanProgress{}, ErrNotFound
	}
	for _, file := range s.files {
		if file.TenantID == tenantID && file.CaptureBatchID == batchID {
			switch file.Status {
			case "uploaded", "queued", "processing":
				return BatchScanProgress{Batch: batch, HasPendingFiles: true}, nil
			}
		}
	}
	return BatchScanProgress{Batch: batch}, nil
}

func (s *MemoryStore) ListBatchSubmissions(_ context.Context, tenantID, batchID string, filter BatchSubmissionFilter) ([]BatchSubmission, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	counts := map[string]BatchSubmission{}
	for _, page := range s.pages {
		if page.TenantID != tenantID || page.CaptureBatchID != batchID || page.Status == "deleted" || page.SubmissionID == "" {
			continue
		}
		if filter.SubmissionID != "" && page.SubmissionID != filter.SubmissionID || page.SubmissionID <= filter.AfterID {
			continue
		}
		item := counts[page.SubmissionID]
		item.SubmissionID = page.SubmissionID
		item.PageCount++
		if page.Status == "ready" {
			item.ReadyPageCount++
		}
		grouping, _ := page.PageIdentity["grouping_status"].(string)
		item.GroupingBlocked = item.GroupingBlocked || (grouping != "" && grouping != "complete")
		counts[page.SubmissionID] = item
	}
	items := make([]BatchSubmission, 0, len(counts))
	for _, item := range counts {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].SubmissionID < items[j].SubmissionID })
	return items[:min(len(items), min(max(filter.Limit, 1), batchSubmissionMaxLimit+1))], nil
}

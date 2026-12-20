package capture

import (
	"context"
	"sort"
)

func (s *MemoryStore) ListPages(_ context.Context, tenantID, batchID string) ([]Page, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Page{}
	for _, x := range s.pages {
		if x.TenantID == tenantID && x.CaptureBatchID == batchID {
			out = append(out, x)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SequenceNo < out[j].SequenceNo })
	return out, nil
}

// ListPagesAfter 使用与 PostgreSQL 相同的筛选和游标顺序。
func (s *MemoryStore) ListPagesAfter(_ context.Context, tenantID, batchID string, filter BatchPageFilter, limit int) ([]Page, error) {
	if limit < 1 || limit > capturePageMaxLimit+1 {
		return nil, ErrInvalidInput
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Page{}
	for _, page := range s.pages {
		if page.TenantID != tenantID || page.CaptureBatchID != batchID || !filter.includes(page) {
			continue
		}
		if filter.After.ID != "" {
			if filter.UseSequence {
				if page.SequenceNo < filter.AfterSequence || (page.SequenceNo == filter.AfterSequence && page.ID <= filter.After.ID) {
					continue
				}
			} else if page.CreatedAt.Before(filter.After.CreatedAt) || (page.CreatedAt.Equal(filter.After.CreatedAt) && page.ID <= filter.After.ID) {
				continue
			}
		}
		out = append(out, page)
	}
	sort.Slice(out, func(i, j int) bool {
		if filter.UseSequence {
			if out[i].SequenceNo != out[j].SequenceNo {
				return out[i].SequenceNo < out[j].SequenceNo
			}
			return out[i].ID < out[j].ID
		}
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *MemoryStore) GetPageBySubmissionPageID(_ context.Context, tenantID, submissionPageID string) (Page, error) {
	if submissionPageID == "" {
		return Page{}, ErrInvalidInput
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, page := range s.pages {
		if page.TenantID == tenantID && page.SubmissionPageID == submissionPageID {
			return page, nil
		}
	}
	return Page{}, ErrNotFound
}

func (s *MemoryStore) ApplyQualityOutcome(_ context.Context, tenantID, submissionPageID, qualityStatus string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := "quality_rejected"
	if qualityStatus == "passed" {
		status = "normalized"
	} else if qualityStatus == "review" {
		status = "needs_review"
	} else if qualityStatus != "failed" {
		return ErrInvalidInput
	}
	for id, page := range s.pages {
		if page.TenantID == tenantID && page.SubmissionPageID == submissionPageID {
			page.Status = status
			if page.PageIdentity == nil {
				page.PageIdentity = map[string]any{}
			}
			page.PageIdentity["quality_status"] = qualityStatus
			page.Revision++
			s.pages[id] = page
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemoryStore) UpdatePage(_ context.Context, tenantID, pageID, actorID string, input UpdatePageInput) (Page, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.pages[pageID]
	if !ok || x.TenantID != tenantID {
		return Page{}, ErrNotFound
	}
	batch := s.batches[x.CaptureBatchID]
	if batch.Status == "completed" || batch.Status == "cancelled" {
		return Page{}, ErrInvalidTransition
	}
	if input.Revision != x.Revision {
		return Page{}, ErrConflict
	}
	if input.RotationDegrees != nil {
		if !validRotation(*input.RotationDegrees) {
			return Page{}, ErrInvalidInput
		}
		x.RotationDegrees = *input.RotationDegrees
		x.Status = "needs_review"
	}
	if input.SequenceNo != nil {
		if *input.SequenceNo <= 0 {
			return Page{}, ErrInvalidInput
		}
		x.SequenceNo = *input.SequenceNo
	}
	x.Revision++
	s.pages[pageID] = x
	return x, nil
}

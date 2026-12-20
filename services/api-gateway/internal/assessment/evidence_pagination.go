package assessment

import "edugrade-enterprise/services/api-gateway/internal/pagination"

// ScoringEvidencePage 按证据写入时间与 ID 返回一段结果。每次翻页仍须指定原租户、答卷与题目。
type ScoringEvidencePage struct {
	Items []ScoringEvidence
	Next  pagination.Cursor
}

func evidencePageLimit(requested int) int {
	if requested <= 0 {
		return 100
	}
	return min(requested, 500)
}

func finishEvidencePage(items []ScoringEvidence, limit int) ScoringEvidencePage {
	if len(items) <= limit {
		return ScoringEvidencePage{Items: items}
	}
	last := items[limit-1]
	return ScoringEvidencePage{Items: items[:limit], Next: pagination.Cursor{CreatedAt: last.CreatedAt, ID: last.ID}}
}

package answergroup

import (
	"context"
	"math"
	"sort"
	"strconv"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
	"github.com/google/uuid"
)

const groupSummaryDefaultLimit = 25
const groupSummaryMaxLimit = 100

type GroupSummary struct {
	ID                  string  `json:"id"`
	MemberCount         int     `json:"member_count"`
	Homogeneity         float64 `json:"homogeneity"`
	Status              string  `json:"status"`
	MinimumSample       int     `json:"minimum_sample"`
	ReviewedSampleCount int     `json:"reviewed_sample_count"`
}

// SummaryCursor 只记录稳定的组大小和 ID。考试、题目和租户仍由每次请求独立限定。
type SummaryCursor struct {
	MemberCount int
	ID          string
}

func decodeSummaryCursor(value string) (SummaryCursor, error) {
	parts, err := pagination.DecodeParts(value, 2)
	if err != nil || parts == nil {
		return SummaryCursor{}, err
	}
	count, err := strconv.ParseInt(parts[0], 10, 32)
	if err != nil || count <= 0 {
		return SummaryCursor{}, pagination.ErrInvalidCursor
	}
	return SummaryCursor{MemberCount: int(count), ID: parts[1]}, nil
}

func (s *PostgresStore) ListSummaries(ctx context.Context, tenantID, examID, questionID string, after SummaryCursor, limit int) ([]GroupSummary, error) {
	if s.db == nil || !validIDs(tenantID, examID, questionID) || limit < 1 || limit > groupSummaryMaxLimit+1 {
		return nil, ErrInvalidInput
	}
	args := []any{tenantID, examID, questionID, limit}
	query := `WITH selected AS MATERIALIZED (
SELECT id,tenant_id,member_count,homogeneity,status,minimum_sample
FROM answer_group WHERE tenant_id=$1::uuid AND exam_id=$2::uuid AND question_id=$3::uuid`
	if after.ID != "" {
		id, err := uuid.Parse(after.ID)
		if err != nil || after.MemberCount < 1 || after.MemberCount > math.MaxInt32 {
			return nil, pagination.ErrInvalidCursor
		}
		query += ` AND (-member_count,id) > ($5::int,$6::uuid)`
		args = append(args, -after.MemberCount, id.String())
	}
	// 先选择一页组再汇总抽检。样本表用成员外键保证计数只包含该组成员。
	query += `
ORDER BY -member_count,id LIMIT $4
)
SELECT g.id::text,g.member_count,g.homogeneity,g.status,g.minimum_sample,reviews.reviewed,reviews.rejected,
       decision.id IS NOT NULL AND decision.confirmed_at IS NULL,
       EXISTS (
         SELECT 1 FROM answer_group_member member
         WHERE member.tenant_id=g.tenant_id AND member.group_id=g.id AND member.is_outlier
           AND NOT EXISTS (
             SELECT 1 FROM answer_group_sample_review review
             WHERE review.tenant_id=member.tenant_id AND review.group_id=member.group_id AND review.segment_id=member.segment_id
           )
       )
FROM selected g
LEFT JOIN answer_group_decision decision ON decision.tenant_id=g.tenant_id AND decision.group_id=g.id
CROSS JOIN LATERAL (
  SELECT count(*) AS reviewed,count(*) FILTER (WHERE outcome='rejected')>0 AS rejected
  FROM answer_group_sample_review review WHERE review.tenant_id=g.tenant_id AND review.group_id=g.id
) reviews
ORDER BY -g.member_count,g.id`
	rows, err := db.ReadQueryer(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]GroupSummary, 0, limit)
	for rows.Next() {
		var item GroupSummary
		var rejected, pendingDecision, pendingOutlier bool
		if err := rows.Scan(&item.ID, &item.MemberCount, &item.Homogeneity, &item.Status, &item.MinimumSample, &item.ReviewedSampleCount,
			&rejected, &pendingDecision, &pendingOutlier); err != nil {
			return nil, err
		}
		item.Status, _ = groupReadiness(item.Status, item.MemberCount, item.MinimumSample, item.ReviewedSampleCount, pendingOutlier, rejected, pendingDecision)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *MemoryStore) ListSummaries(_ context.Context, tenantID, examID, questionID string, after SummaryCursor, limit int) ([]GroupSummary, error) {
	if limit < 1 || limit > groupSummaryMaxLimit+1 {
		return nil, ErrInvalidInput
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := []GroupSummary{}
	for key, group := range s.groups {
		if keyTenant(key) == tenantID && group.ExamID == examID && group.QuestionID == questionID &&
			(after.ID == "" || group.MemberCount < after.MemberCount || group.MemberCount == after.MemberCount && group.ID > after.ID) {
			items = append(items, GroupSummary{ID: group.ID, MemberCount: group.MemberCount, Homogeneity: group.Homogeneity,
				Status: group.Status, MinimumSample: group.MinimumSample, ReviewedSampleCount: group.ReviewedSampleCount})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].MemberCount != items[j].MemberCount {
			return items[i].MemberCount > items[j].MemberCount
		}
		return items[i].ID < items[j].ID
	})
	return items[:min(len(items), limit)], nil
}

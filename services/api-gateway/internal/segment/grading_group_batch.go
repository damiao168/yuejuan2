package segment

import (
	"context"
	"encoding/json"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

type gradingGroupBatchReader interface {
	getGradingGroups(context.Context, string, []string) (map[string]*GradingGroupCrop, error)
}

// ReadGradingGroups 只用于核对已授权的整区导航，不授予图片读取权限。
// 只实现单题读取的存储沿用原路径。批量查询失败时不能逐题重试或放行未核实的引用。
func ReadGradingGroups(ctx context.Context, reader GradingGroupReader, tenantID string, ids []string) (map[string]*GradingGroupCrop, error) {
	if service, ok := reader.(*ImageService); ok {
		if batch, ok := service.segments.(gradingGroupBatchReader); ok {
			return batch.getGradingGroups(ctx, tenantID, ids)
		}
	}
	groups := make(map[string]*GradingGroupCrop, len(ids))
	for _, id := range ids {
		if group, err := reader.GetGradingGroup(ctx, tenantID, id); err == nil && group != nil {
			groups[id] = group
		}
	}
	return groups, nil
}

func (s *PostgresStore) getGradingGroups(ctx context.Context, tenantID string, ids []string) (map[string]*GradingGroupCrop, error) {
	// 与整区成员数和任务查询的上限一致，不能通过批量入口遍历整套试卷。
	if len(ids) > 500 {
		return nil, ErrInvalidInput
	}
	groups := make(map[string]*GradingGroupCrop, len(ids))
	ids = db.CanonicalUUIDFilters(ids)
	if len(ids) == 0 {
		return groups, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT s.id::text,s.question_id::text,s.normalized_bbox
FROM answer_segment s
JOIN submission sub ON sub.tenant_id=s.tenant_id AND sub.id=s.submission_id
WHERE s.tenant_id=$1 AND s.id=ANY($2::uuid[]) AND s.deleted_at IS NULL
LIMIT 500`, tenantID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, questionID string
		var raw []byte
		if err := rows.Scan(&id, &questionID, &raw); err != nil {
			return nil, err
		}
		var box map[string]any
		if err := json.Unmarshal(raw, &box); err != nil {
			continue
		}
		// 一个题块的历史数据损坏时仅省略该项，仍按单题规则验证成员和裁剪框。
		if group, err := ParseGradingGroupCrop(box, questionID); err == nil && group != nil {
			groups[id] = group
		}
	}
	return groups, rows.Err()
}

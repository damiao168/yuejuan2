package goldpaper

import (
	"context"
	"encoding/json"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
)

// ListTeacherReferenceCases 读取题目下生效的审批摘要。审批切换版本时，主记录和版本来自同一次查询的快照。
func (s *PostgresStore) ListTeacherReferenceCases(ctx context.Context, tenantID, examID, questionID string) ([]TeacherReferenceCase, error) {
	items := []TeacherReferenceCase{}
	// 原读路径按规范 UUID 字符串匹配考试和题目；保留空结果行为，同时使用 UUID 列索引。
	for _, value := range []string{examID, questionID} {
		id, err := uuid.Parse(value)
		if err != nil || id.String() != value {
			return items, nil
		}
	}

	// 每份金标按唯一键查询生效版本，保留索引点查条件。来源成绩和审批人身份无需进入结果。
	rows, err := db.ReadQueryer(ctx, s.db).QueryContext(ctx, `
SELECT gp.id::text,gp.submission_id::text,v.version,v.reference_score::float8,v.max_score::float8,
       v.explanation,v.trait_scores_json,v.error_tags_json
FROM grading_gold_paper gp
JOIN LATERAL (
  SELECT version,reference_score,max_score,explanation,trait_scores_json,error_tags_json
  FROM grading_gold_paper_version
  WHERE tenant_id=gp.tenant_id AND gold_paper_id=gp.id AND version=gp.active_version
    AND approved_at IS NOT NULL AND approved_by IS NOT NULL
  LIMIT 1
) v ON true
WHERE gp.tenant_id=$1::uuid AND gp.exam_id=$2::uuid AND gp.question_id=$3::uuid
  AND gp.status='active'
ORDER BY gp.created_at,gp.id`, tenantID, examID, questionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item TeacherReferenceCase
		var traitsJSON, tagsJSON []byte
		if err := rows.Scan(&item.GoldPaperID, &item.SubmissionID, &item.Version, &item.ReferenceScore, &item.MaxScore,
			&item.Explanation, &traitsJSON, &tagsJSON); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(traitsJSON, &item.TraitScores); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(tagsJSON, &item.ErrorTags); err != nil {
			return nil, err
		}
		// 维持既有教师响应中空错误标签序列化为 null 的行为。
		if len(item.ErrorTags) == 0 {
			item.ErrorTags = nil
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

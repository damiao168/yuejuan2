package auth

import (
	"context"
	"database/sql"
	"errors"
)

type submittedArbitrationGradeReader interface {
	SubmittedArbitrationGradeID(context.Context, string, string, string) (string, error)
}

// SubmittedArbitrationGradeID 只接受已结束双评会话指向的本人仲裁终分。
// 即使存在同题段的其它评分，也不能用它恢复这次提交的收据。
func (s *PostgresStore) SubmittedArbitrationGradeID(ctx context.Context, tenantID, taskID, actorID string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `
SELECT g.id::text
FROM arbitration_task t
JOIN double_mark_session d ON d.tenant_id=t.tenant_id AND d.id=t.double_mark_session_id AND d.arbitration_task_id=t.id
  AND d.exam_id=t.exam_id AND d.submission_id=t.submission_id AND d.answer_segment_id=t.answer_segment_id
  AND d.question_id=t.question_id AND d.status='arbitrated' AND d.deleted_at IS NULL
JOIN final_grade g ON g.tenant_id=t.tenant_id AND g.id=d.final_grade_id AND g.double_mark_session_id=d.id AND g.arbitration_task_id=t.id
  AND g.exam_id=t.exam_id AND g.submission_id=t.submission_id AND g.answer_segment_id=t.answer_segment_id
  AND g.question_id=t.question_id AND g.source='arbitration' AND g.created_by=$3::uuid AND g.deleted_at IS NULL
JOIN submission s ON s.tenant_id=t.tenant_id AND s.id=t.submission_id AND s.exam_id=t.exam_id AND s.deleted_at IS NULL
JOIN answer_segment a ON a.tenant_id=t.tenant_id AND a.id=t.answer_segment_id AND a.submission_id=s.id AND a.question_id=t.question_id AND a.deleted_at IS NULL
WHERE t.tenant_id=$1::uuid AND t.id=$2::uuid AND t.assigned_to=$3::uuid AND t.status='submitted' AND t.deleted_at IS NULL`, tenantID, taskID, actorID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

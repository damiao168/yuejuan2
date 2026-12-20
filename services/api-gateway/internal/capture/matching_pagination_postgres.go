package capture

import (
	"context"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

func matchingBatchExamID(ctx context.Context, q collectionQueryer, tenantID, batchID string) (string, error) {
	var examID string
	err := q.QueryRowContext(ctx, `SELECT exam_id::text FROM capture_batch WHERE tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL`, tenantID, batchID).Scan(&examID)
	return examID, mapNotFound(err)
}

const matchingSubmissionInBatch = `EXISTS (
 SELECT 1 FROM capture_page p
 WHERE p.tenant_id=s.tenant_id AND p.capture_batch_id=$2::uuid AND p.submission_id=s.id AND p.deleted_at IS NULL
)`

// ListMatchingSubmissions 按答卷游标读取摘要；只为本页答卷读取冻结姓名和当前批次页数。
func (s *PostgresStore) ListMatchingSubmissions(ctx context.Context, tenantID, batchID string, filter MatchingSubmissionFilter) (MatchingSubmissionPage, error) {
	examID, err := matchingBatchExamID(ctx, s.db, tenantID, batchID)
	if err != nil {
		return MatchingSubmissionPage{}, err
	}
	limit := min(max(filter.Limit, 1), capturePageMaxLimit)
	args := []any{tenantID, batchID, examID, limit + 1}
	where := ""
	if filter.SubmissionID != "" {
		where = " AND s.id=$5::uuid"
		args = append(args, filter.SubmissionID)
	} else if filter.AfterID != "" {
		where = " AND s.id>$5::uuid"
		args = append(args, filter.AfterID)
	}
	// 状态为 deleted 的页仍可能参与人工恢复。页数和分页读沿用既有匹配界面的软删除判定。
	rows, err := s.db.QueryContext(ctx, `
WITH selected AS MATERIALIZED (
 SELECT s.id,s.tenant_id,s.exam_id,s.student_id,s.candidate_no,s.identity_status,s.identity_revision
 FROM submission s
 WHERE s.tenant_id=$1 AND s.exam_id=$3::uuid AND s.deleted_at IS NULL AND `+matchingSubmissionInBatch+where+`
 ORDER BY s.id LIMIT $4
)
SELECT s.id::text,COALESCE(s.student_id::text,''),COALESCE(c.student_name_snapshot,''),
       COALESCE(c.student_no_snapshot,''),COALESCE(c.class_name_snapshot,''),COALESCE(s.candidate_no,''),
       s.identity_status,s.identity_revision,
       (SELECT count(*) FROM capture_page p WHERE p.tenant_id=s.tenant_id AND p.capture_batch_id=$2::uuid
        AND p.submission_id=s.id AND p.deleted_at IS NULL)
FROM selected s
LEFT JOIN exam_candidate_snapshot c ON c.tenant_id=s.tenant_id AND c.exam_id=s.exam_id AND c.student_id=s.student_id
ORDER BY s.id`, args...)
	if err != nil {
		return MatchingSubmissionPage{}, err
	}
	defer rows.Close()
	items := []MatchingSubmissionSummary{}
	for rows.Next() {
		var item MatchingSubmissionSummary
		if err = rows.Scan(&item.ID, &item.StudentID, &item.StudentName, &item.StudentNo, &item.StudentClassName,
			&item.CandidateNo, &item.IdentityStatus, &item.IdentityRevision, &item.PageCount); err != nil {
			return MatchingSubmissionPage{}, err
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return MatchingSubmissionPage{}, err
	}
	items, hasMore, cursor := finishMatchingPage(items, limit, func(item MatchingSubmissionSummary) string { return item.ID })
	return MatchingSubmissionPage{View: "submissions", BatchID: batchID, ExamID: examID, Submissions: items, HasMore: hasMore, NextCursor: cursor}, nil
}

// ListMatchingCandidates 以选中的答卷为范围搜索冻结名册。只排除同批其他已匹配答卷占用的学生。
func (s *PostgresStore) ListMatchingCandidates(ctx context.Context, tenantID, batchID string, filter MatchingCandidateFilter) (MatchingCandidatePage, error) {
	examID, err := matchingBatchExamID(ctx, s.db, tenantID, batchID)
	if err != nil {
		return MatchingCandidatePage{}, err
	}
	var selectedID string
	err = s.db.QueryRowContext(ctx, `
SELECT s.id::text FROM submission s
WHERE s.tenant_id=$1 AND s.exam_id=$3::uuid AND s.id=$4::uuid AND s.deleted_at IS NULL AND `+matchingSubmissionInBatch,
		tenantID, batchID, examID, filter.SubmissionID).Scan(&selectedID)
	if err != nil {
		return MatchingCandidatePage{}, mapNotFound(err)
	}
	limit := min(max(filter.Limit, 1), capturePageMaxLimit)
	args := []any{tenantID, batchID, examID, selectedID, limit + 1, db.EscapeLikePattern(filter.Search)}
	query := `
SELECT c.student_id::text,c.student_no_snapshot,c.student_name_snapshot,c.class_id_snapshot::text,c.class_name_snapshot
FROM exam_candidate_snapshot c
WHERE c.tenant_id=$1 AND c.exam_id=$3::uuid
  AND ($6='' OR c.student_name_snapshot ILIKE '%'||$6||'%' ESCAPE chr(92)
    OR c.student_no_snapshot ILIKE '%'||$6||'%' ESCAPE chr(92)
    OR c.class_name_snapshot ILIKE '%'||$6||'%' ESCAPE chr(92))
  AND NOT EXISTS (
    SELECT 1 FROM submission s
    WHERE s.tenant_id=c.tenant_id AND s.exam_id=c.exam_id AND s.student_id=c.student_id
      AND s.id<>$4::uuid AND s.identity_status='matched' AND s.deleted_at IS NULL AND ` + matchingSubmissionInBatch + `
  )`
	if filter.AfterID != "" {
		// 游标只暴露学生 ID；从同场冻结记录恢复排序位置，避免长班名和学号把游标撑大。
		query += ` AND (c.class_name_snapshot,c.student_no_snapshot,c.student_id)>(
 SELECT a.class_name_snapshot,a.student_no_snapshot,a.student_id
 FROM exam_candidate_snapshot a WHERE a.tenant_id=$1 AND a.exam_id=$3::uuid AND a.student_id=$7::uuid
)`
		args = append(args, filter.AfterID)
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY c.class_name_snapshot,c.student_no_snapshot,c.student_id LIMIT $5`, args...)
	if err != nil {
		return MatchingCandidatePage{}, err
	}
	defer rows.Close()
	items := []StudentCandidate{}
	for rows.Next() {
		var item StudentCandidate
		if err = rows.Scan(&item.ID, &item.StudentNo, &item.Name, &item.ClassID, &item.ClassName); err != nil {
			return MatchingCandidatePage{}, err
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return MatchingCandidatePage{}, err
	}
	items, hasMore, cursor := finishMatchingPage(items, limit, func(item StudentCandidate) string { return item.ID })
	return MatchingCandidatePage{View: "candidates", BatchID: batchID, ExamID: examID, Candidates: items, HasMore: hasMore, NextCursor: cursor}, nil
}

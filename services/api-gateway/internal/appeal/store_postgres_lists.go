package appeal

import (
	"context"
	"database/sql"
	"fmt"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

func (s *PostgresStore) ListAppeals(ctx context.Context, tenantID string, filter ListFilter) ([]Appeal, error) {
	scopeArgs, err := appealScopeArgs(tenantID, filter.AccessScope)
	if err != nil {
		return nil, err
	}
	// 旧等值条件只匹配规范 UUID。非法条件返回空列表，作用域不合法时仍优先拒绝。
	exam, validExam := db.OptionalCanonicalUUIDFilter(filter.ExamID)
	student, validStudent := db.OptionalCanonicalUUIDFilter(filter.StudentID)
	assignee, validAssignee := db.OptionalCanonicalUUIDFilter(filter.AssignedTo)
	if !validExam || !validStudent || !validAssignee {
		return []Appeal{}, nil
	}
	// 游标与排序都按创建时间和申诉 ID 降序。只有空游标可以从首页开始。
	cursor, valid := db.OptionalCanonicalUUIDFilter(filter.CursorID)
	if !valid {
		return nil, pagination.ErrInvalidCursor
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT `+appealColumns("a")+`, e.name, e.subject, sg.anonymous_code
FROM appeal a
JOIN exam e ON e.tenant_id = a.tenant_id AND e.id = a.exam_id
JOIN submission_grade sg ON sg.tenant_id = a.tenant_id AND sg.id = a.submission_grade_id
WHERE a.tenant_id = $1 AND a.deleted_at IS NULL
  AND ($2::uuid IS NULL OR a.exam_id = $2::uuid)
  AND ($3::uuid IS NULL OR a.student_id = $3::uuid)
  AND ($4 = '' OR a.status = $4)
  AND ($5::uuid IS NULL OR a.assigned_to = $5::uuid)
  AND ($7::uuid IS NULL OR (a.created_at, a.id) < ($6, $7::uuid))
  AND `+appealScopePredicate(9)+`
ORDER BY a.created_at DESC, a.id DESC
LIMIT NULLIF($8, 0)
`, append([]any{tenantID, exam, student, filter.Status, assignee,
		filter.CursorCreatedAt, cursor, filter.Limit}, scopeArgs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Appeal{}
	for rows.Next() {
		item, err := scanAppealSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *PostgresStore) Statistics(ctx context.Context, tenantID string, filter StatisticsFilter) (AppealStatistics, error) {
	scopeArgs, err := appealScopeArgs(tenantID, filter.AccessScope)
	if err != nil {
		return AppealStatistics{}, err
	}
	out := AppealStatistics{ByStatus: map[string]int{}}
	exam, validExam := db.OptionalCanonicalUUIDFilter(filter.ExamID)
	if !validExam {
		return out, nil
	}
	args := append([]any{tenantID, exam}, scopeArgs...)
	// 三项聚合使用同一作用域谓词；先筛选申诉，再计算数量、调分和处理时长。
	rows, err := s.db.QueryContext(ctx, `
SELECT a.status, COUNT(*)
FROM appeal a
JOIN exam e ON e.tenant_id=a.tenant_id AND e.id=a.exam_id
WHERE a.tenant_id = $1 AND a.deleted_at IS NULL AND ($2::uuid IS NULL OR a.exam_id = $2::uuid)
  AND `+appealScopePredicate(3)+`
GROUP BY a.status
`, args...)
	if err != nil {
		return AppealStatistics{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return AppealStatistics{}, err
		}
		out.ByStatus[status] = count
		out.Total += count
	}
	if err := rows.Err(); err != nil {
		return AppealStatistics{}, err
	}
	if err := rows.Close(); err != nil {
		return AppealStatistics{}, err
	}
	if err := s.db.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM score_adjustment sa
JOIN appeal a ON a.tenant_id = sa.tenant_id AND a.id = sa.appeal_id
JOIN exam e ON e.tenant_id=a.tenant_id AND e.id=a.exam_id
WHERE sa.tenant_id = $1 AND sa.deleted_at IS NULL AND a.deleted_at IS NULL AND ($2::uuid IS NULL OR a.exam_id = $2::uuid)
  AND `+appealScopePredicate(3)+`
`, args...).Scan(&out.ScoreAdjustedCount); err != nil {
		return AppealStatistics{}, err
	}
	var avg sql.NullFloat64
	if err := s.db.QueryRowContext(ctx, `
SELECT AVG(EXTRACT(EPOCH FROM (a.reviewed_at - a.created_at)) / 3600.0)
FROM appeal a
JOIN exam e ON e.tenant_id=a.tenant_id AND e.id=a.exam_id
WHERE a.tenant_id = $1 AND a.deleted_at IS NULL AND a.reviewed_at IS NOT NULL AND ($2::uuid IS NULL OR a.exam_id = $2::uuid)
  AND `+appealScopePredicate(3)+`
`, args...).Scan(&avg); err != nil {
		return AppealStatistics{}, err
	}
	if avg.Valid {
		out.AverageHandleHours = avg.Float64
	}
	return out, nil
}

func appealScopeArgs(tenantID string, scope *auth.AccessScope) ([]any, error) {
	empty := []string{}
	if scope == nil {
		return []any{true, empty, empty, empty, empty, empty, empty}, nil
	}
	if scope.TenantID != tenantID {
		return nil, ErrForbidden
	}
	schools := db.CanonicalUUIDFilters(scope.ManagedSchoolIDs())
	if scope.RestrictsToManagedSchools() {
		// 兼任阅卷或仲裁的学校管理员仍只读本校。转校前的分派不能出现在管理列表或汇总中。
		return []any{false, schools, empty, empty, empty, empty, empty}, nil
	}
	assigned := []string{}
	if scope.AssignedOnly {
		assigned = db.CanonicalUUIDFilters([]string{scope.ActorID})
	}
	// 范围中的无效历史值保持零匹配，不能经数据库转换匹配到真实学校或分派。
	return []any{scope.TenantWide || scope.IsPlatform, db.CanonicalUUIDFilters(schools), db.CanonicalUUIDFilters(scope.ExamIDs),
		db.CanonicalUUIDFilters(scope.SubmissionIDs), db.CanonicalUUIDFilters(scope.ClassIDs),
		db.CanonicalUUIDFilters([]string{scope.StudentID}), assigned}, nil
}

func appealScopePredicate(start int) string {
	// 占位符由固定查询的位置生成；所有范围 ID 都作为参数传入，不插入 SQL。
	// 班级角色派生的 school_id 仅用于导航，只有可信学校级角色能按全校筛选。
	return fmt.Sprintf(`($%d::boolean
    OR e.school_id = ANY($%d::uuid[])
    OR a.exam_id = ANY($%d::uuid[])
    OR a.submission_id = ANY($%d::uuid[])
    OR EXISTS (SELECT 1 FROM exam_class ec WHERE ec.tenant_id=a.tenant_id AND ec.exam_id=a.exam_id
      AND ec.deleted_at IS NULL AND ec.class_id = ANY($%d::uuid[]))
    OR a.student_id = ANY($%d::uuid[])
    OR a.assigned_to = ANY($%d::uuid[]))`,
		start, start+1, start+2, start+3, start+4, start+5, start+6)
}

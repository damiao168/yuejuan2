package auth

import (
	"context"
	"strings"

	database "edugrade-enterprise/services/api-gateway/internal/db"
)

func (s *PostgresStore) ResolveAccessScope(ctx context.Context, user User) (AccessScope, error) {
	return s.resolveAccessScope(ctx, user, false)
}

// ResolveReviewTaskListScope 保留持久化声明和管理学校绑定。复核及仲裁的列表查询直接检查当前分派和考试所属学校。
func (s *PostgresStore) ResolveReviewTaskListScope(ctx context.Context, user User) (AccessScope, error) {
	return s.resolveAccessScope(ctx, user, true)
}

func (s *PostgresStore) resolveAccessScope(ctx context.Context, user User, reviewTaskList bool) (AccessScope, error) {
	scope, err := ResolveDeclaredAccessScope(user)
	if err != nil {
		return AccessScope{}, err
	}
	if scope.IsPlatform || scope.TenantWide {
		return scope, nil
	}

	// 登录和请求鉴权都先解析数据范围，再把用户写入请求上下文。
	// 任务关系受 RLS 保护，须用已验证账户的租户读取，否则本人任务也会被过滤。
	ctx = database.WithTenant(ctx, user.TenantID)
	kinds := declaredRelationshipKinds(user.DataScope)
	if IsReviewTeacherRoles(user.Roles) {
		kinds = map[string]bool{"exam_task": true}
	}
	if kinds["school"] {
		// 管理学校列表还会传给其他查询。只保留规范 ID，单个声明中的逗号不能拆成多项授权。
		scope.schoolManagementIDs = database.CanonicalUUIDFilters(scope.schoolManagementIDs)
		scope.SchoolIDs = database.CanonicalUUIDFilters(scope.SchoolIDs)
	}
	assigned := (kinds["assigned"] || kinds["exam_task"]) && !scope.RestrictsToManagedSchools()
	// 未声明任务范围的旧阅卷账户仍按有效任务派生考试范围；列表的 class 模式依赖这些考试 ID。
	if reviewTaskList && (!assigned || scope.AssignedOnly) {
		if !kinds["school"] {
			return scope, nil
		}
		var schoolID string
		err := s.db.QueryRowContext(ctx, `
SELECT COALESCE((
  SELECT u.school_id::text FROM app_user u
  WHERE u.tenant_id=$1::uuid AND u.id=$2::uuid AND u.deleted_at IS NULL
), '')
`, user.TenantID, user.ID).Scan(&schoolID)
		if err != nil {
			return AccessScope{}, err
		}
		scope.schoolManagementIDs = append(scope.schoolManagementIDs, schoolID)
		scope.SchoolIDs = append(scope.SchoolIDs, schoolID)
		return scope.normalized(), nil
	}
	if kinds["school"] {
		var schoolIDs, gradeIDs, classIDs, examIDs []string
		err = s.db.QueryRowContext(ctx, `
WITH scoped_school AS (
  SELECT u.school_id AS id FROM app_user u
  WHERE u.tenant_id=$1::uuid AND u.id=$2::uuid AND u.school_id IS NOT NULL AND u.deleted_at IS NULL
  UNION SELECT unnest($3::uuid[])
)
SELECT
  COALESCE((SELECT array_agg(id::text) FROM scoped_school), '{}'),
  COALESCE((SELECT array_agg(DISTINCT g.id::text) FROM grade g JOIN scoped_school ss ON ss.id=g.school_id WHERE g.tenant_id=$1::uuid AND g.deleted_at IS NULL), '{}'),
  COALESCE((SELECT array_agg(DISTINCT c.id::text) FROM school_class c JOIN scoped_school ss ON ss.id=c.school_id WHERE c.tenant_id=$1::uuid AND c.deleted_at IS NULL), '{}'),
  COALESCE((SELECT array_agg(DISTINCT e.id::text) FROM exam e JOIN scoped_school ss ON ss.id=e.school_id WHERE e.tenant_id=$1::uuid AND e.deleted_at IS NULL), '{}')
`, user.TenantID, user.ID, scope.schoolManagementIDs).Scan(pqArray(&schoolIDs), pqArray(&gradeIDs), pqArray(&classIDs), pqArray(&examIDs))
		if err != nil {
			return AccessScope{}, err
		}
		scope.schoolManagementIDs = schoolIDs
		scope.SchoolIDs = append(scope.SchoolIDs, schoolIDs...)
		scope.GradeIDs = append(scope.GradeIDs, gradeIDs...)
		scope.ClassIDs = append(scope.ClassIDs, classIDs...)
		scope.ExamIDs = append(scope.ExamIDs, examIDs...)
	}
	if assigned {
		var reviewTaskIDs, arbitrationTaskIDs, examIDs, submissionIDs []string
		// 一次读取本人有效分派，再从同一批任务派生考试和答卷范围。
		err = s.db.QueryRowContext(ctx, `
WITH assigned_tasks AS (
  SELECT true AS is_review, id, exam_id, submission_id
  FROM review_task
  WHERE tenant_id=$1::uuid AND assigned_to=$2::uuid AND status IN ('assigned','in_progress','returned') AND deleted_at IS NULL
  UNION ALL
  SELECT false AS is_review, id, exam_id, submission_id
  FROM arbitration_task
  WHERE tenant_id=$1::uuid AND assigned_to=$2::uuid AND status IN ('assigned','in_progress') AND deleted_at IS NULL
)
SELECT
  COALESCE(array_agg(id::text) FILTER (WHERE is_review), '{}'),
  COALESCE(array_agg(id::text) FILTER (WHERE NOT is_review), '{}'),
  COALESCE(array_agg(DISTINCT exam_id::text), '{}'),
  COALESCE(array_agg(DISTINCT submission_id::text), '{}')
FROM assigned_tasks
`, user.TenantID, user.ID).Scan(pqArray(&reviewTaskIDs), pqArray(&arbitrationTaskIDs), pqArray(&examIDs), pqArray(&submissionIDs))
		if err != nil {
			return AccessScope{}, err
		}
		scope.ReviewTaskIDs = append(scope.ReviewTaskIDs, reviewTaskIDs...)
		scope.ArbitrationTaskIDs = append(scope.ArbitrationTaskIDs, arbitrationTaskIDs...)
		scope.ExamIDs = append(scope.ExamIDs, examIDs...)
		scope.SubmissionIDs = append(scope.SubmissionIDs, submissionIDs...)
	}
	return scope.normalized(), nil
}

func declaredRelationshipKinds(dataScope map[string]any) map[string]bool {
	out := map[string]bool{}
	var visit func(map[string]any)
	visit = func(scope map[string]any) {
		if kind, ok := scope["scope"].(string); ok {
			out[strings.TrimSpace(kind)] = true
		}
		for _, raw := range scope {
			if nested, ok := raw.(map[string]any); ok {
				visit(nested)
			}
		}
	}
	visit(dataScope)
	return out
}

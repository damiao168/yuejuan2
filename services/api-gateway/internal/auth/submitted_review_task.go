package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
)

type submittedReviewGradeReader interface {
	SubmittedReviewGradeID(context.Context, string, string, string) (string, error)
}

// CanReadSubmittedReviewTask 每次回看都核验当前负责人和本人正式评分；改派、任务或评分软删除后不再放行。
// 不派生考试、提交或文件 ID，原图与具体阅卷路由仍继续执行各自的权限检查。
func (s *PostgresStore) CanReadSubmittedReviewTask(ctx context.Context, tenantID, taskID, reviewerID string) (bool, error) {
	id, err := s.SubmittedReviewGradeID(ctx, tenantID, taskID, reviewerID)
	return id != "", err
}

// SubmittedReviewGradeID 返回本人的正式评分标识，供提交收据与当前评分核对。
func (s *PostgresStore) SubmittedReviewGradeID(ctx context.Context, tenantID, taskID, reviewerID string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `
SELECT g.id::text FROM review_task t
JOIN human_grade g ON g.tenant_id=t.tenant_id AND g.review_task_id=t.id AND g.answer_segment_id=t.answer_segment_id
WHERE t.tenant_id=$1::uuid AND t.id=$2::uuid AND t.assigned_to=$3::uuid
  AND t.status IN ('submitted','completed') AND t.deleted_at IS NULL
  AND g.reviewer_id=$3::uuid AND g.deleted_at IS NULL
ORDER BY g.created_at DESC,g.id DESC LIMIT 1`, tenantID, taskID, reviewerID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func authorizeTaskSubmission(resolver ResourceBoundaryResolver, r *http.Request, scope AccessScope, boundary ResourceBoundary, allowed bool) (taskSubmissionBoundary, bool, error) {
	if boundary.TenantID != scope.TenantID || scope.ActorID == "" || boundary.AssignedTo != scope.ActorID ||
		(scope.RestrictsToManagedSchools() && !scope.ManagesSchool(boundary.SchoolID)) {
		return taskSubmissionBoundary{}, false, nil
	}
	submission := taskSubmissionBoundary{boundary: boundary}
	switch boundary.ResourceType {
	case "review_task":
		if reader, ok := resolver.(submittedReviewGradeReader); ok {
			submission.readGradeID = reader.SubmittedReviewGradeID
		}
	case "arbitration_task":
		if reader, ok := resolver.(submittedArbitrationGradeReader); ok {
			submission.readGradeID = reader.SubmittedArbitrationGradeID
		}
	default:
		return taskSubmissionBoundary{}, false, nil
	}
	switch boundary.TaskStatus {
	case "assigned", "in_progress":
		return submission, allowed, nil
	case "returned":
		return submission, boundary.ResourceType == "review_task" && allowed, nil
	case "completed":
		if boundary.ResourceType != "review_task" {
			return taskSubmissionBoundary{}, false, nil
		}
	case "submitted":
		// 整校、整租户权限也不能把已提交任务当作活动分派。
	case "":
		// 旧内存边界可能只提供分派关系。仲裁须有明确的任务分派，整校或整租户权限不能补足状态。
		if allowed && (boundary.ResourceType == "review_task" || containsID(scope.ArbitrationTaskIDs, boundary.ResourceID)) {
			return submission, true, nil
		}
	default:
		return taskSubmissionBoundary{}, false, nil
	}
	if submission.readGradeID == nil {
		return taskSubmissionBoundary{}, false, nil
	}
	// 已提交任务不加入活动分派。只回传正式评分标识，由幂等层查找原收据。
	id, err := submission.readGradeID(r.Context(), scope.TenantID, boundary.ResourceID, scope.ActorID)
	submission.gradeID = id
	return submission, id != "", err
}

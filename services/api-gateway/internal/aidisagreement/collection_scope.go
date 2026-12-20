package aidisagreement

import (
	"context"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
)

func allowsCollectionDisagreement(ctx context.Context, tenantID string, access auth.ExamCollectionAccess, item Disagreement) (bool, error) {
	if err := access.Validate(tenantID); err != nil {
		return false, err
	}
	if access.Scope == nil {
		return true, nil
	}
	if access.Resolver != nil {
		return access.Allows(ctx, tenantID, "ai_human_disagreement", item.ID, item.ExamID)
	}
	return auth.AllowsResourceBoundary(*access.Scope, auth.ResourceBoundary{
		TenantID: tenantID, ResourceType: "ai_human_disagreement", ResourceID: item.ID,
		ExamID: item.ExamID, SubmissionID: item.SubmissionID,
	}), nil
}

func disagreementCollectionArgs(tenantID string, access auth.ExamCollectionAccess) ([]any, error) {
	args, err := access.SQLArgs(tenantID)
	if err != nil {
		return nil, err
	}
	if access.Scope == nil || access.Management || access.Scope.RestrictsToManagedSchools() {
		return append(args, []string{}, nil, false), nil
	}
	scope := *access.Scope
	student, validStudent := db.OptionalCanonicalUUIDFilter(scope.StudentID)
	if !validStudent {
		student = nil
	}
	return append(args, db.CanonicalUUIDFilters(scope.SubmissionIDs), student, scope.AssignedOnly), nil
}

// 学校管理员的集合查询只使用管理学校。纯阅卷人员的分派只授权具体答卷。
// 参数顺序固定为租户、全租户、管理学校、班级、考试、分派答卷、本人学生、仅分派。
const disagreementCollectionPredicate = `($2 OR EXISTS(
 SELECT 1 FROM submission collection_submission
 JOIN exam collection_exam ON collection_exam.tenant_id=collection_submission.tenant_id AND collection_exam.id=collection_submission.exam_id
 WHERE collection_submission.tenant_id=$1::uuid AND collection_submission.id=ai_human_disagreement.submission_id AND collection_submission.deleted_at IS NULL
 AND (collection_submission.id=ANY($6::uuid[]) OR collection_submission.student_id=$7::uuid
 OR ((NOT $8 OR collection_exam.school_id=ANY($3::uuid[]))
 AND (collection_exam.school_id=ANY($3::uuid[]) OR collection_exam.id=ANY($5::uuid[])
 OR EXISTS(SELECT 1 FROM exam_class collection_class WHERE collection_class.tenant_id=collection_exam.tenant_id AND collection_class.exam_id=collection_exam.id AND collection_class.deleted_at IS NULL AND collection_class.class_id=ANY($4::uuid[])))))))`

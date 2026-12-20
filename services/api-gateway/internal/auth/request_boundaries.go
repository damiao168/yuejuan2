package auth

import (
	"context"
	"net/http"
	"reflect"
)

type requestBoundaries map[requestBoundaryTarget]ResourceBoundary

type authorizedBoundariesKey struct{}

type authorizedBoundaries struct {
	// 学生身份也影响部分归属解析，同一请求更换身份后必须重新查。
	tenantID, actorID, studentID string
	resolver                     ResourceBoundaryResolver
	boundaries                   requestBoundaries
}

type taskSubmissionBoundaryKey struct{}

type taskSubmissionBoundary struct {
	boundary    ResourceBoundary
	gradeID     string
	readGradeID func(context.Context, string, string, string) (string, error)
}

// AuthorizedResourceBoundaryFromContext 只读取守卫为当前身份核验并缓存的目标。
func AuthorizedResourceBoundaryFromContext(ctx context.Context, user User, resourceType, resourceID string) (ResourceBoundary, bool) {
	scope, scoped := AccessScopeFromContext(ctx)
	value, ok := ctx.Value(authorizedBoundariesKey{}).(authorizedBoundaries)
	if !ok || !scoped || value.tenantID != user.TenantID || value.actorID != user.ID ||
		scope.TenantID != user.TenantID || scope.ActorID != user.ID || value.studentID != scope.StudentID {
		return ResourceBoundary{}, false
	}
	boundary, ok := value.boundaries[requestBoundaryTarget{resourceType: resourceType, resourceID: resourceID}]
	if !ok || boundary.TenantID != user.TenantID || boundary.ResourceType != resourceType || boundary.ResourceID != resourceID {
		return ResourceBoundary{}, false
	}
	return boundary, true
}

// TaskSubmissionBoundaryFromContext 只返回本次阅卷或仲裁提交门禁核验过的目标。
// gradeID 非空表示已退出活动分派，仅可重放含同一正式评分的收据。
func TaskSubmissionBoundaryFromContext(ctx context.Context, user User, taskID string) (boundary ResourceBoundary, gradeID string, ok bool) {
	value, ok := taskSubmissionBoundaryForUser(ctx, user, taskID)
	return value.boundary, value.gradeID, ok
}

// CurrentTaskSubmissionGradeID 供幂等层处理与正式提交并发的收据查询。
// 任务门禁可能先看到活动分派，等到收据准备好时必须重新核对正式评分。
func CurrentTaskSubmissionGradeID(ctx context.Context, user User, taskID string) (string, error) {
	value, ok := taskSubmissionBoundaryForUser(ctx, user, taskID)
	if !ok || value.readGradeID == nil {
		return "", nil
	}
	return value.readGradeID(ctx, user.TenantID, taskID, user.ID)
}

func taskSubmissionBoundaryForUser(ctx context.Context, user User, taskID string) (taskSubmissionBoundary, bool) {
	value, ok := ctx.Value(taskSubmissionBoundaryKey{}).(taskSubmissionBoundary)
	if !ok || value.boundary.TenantID != user.TenantID || value.boundary.AssignedTo != user.ID || value.boundary.ResourceID != taskID {
		return taskSubmissionBoundary{}, false
	}
	return value, true
}

func withAuthorizedRequestBoundaries(r *http.Request, scope AccessScope, resolver ResourceBoundaryResolver, boundaries requestBoundaries) *http.Request {
	if len(boundaries) == 0 {
		return r
	}
	value := authorizedBoundaries{tenantID: scope.TenantID, actorID: scope.ActorID, studentID: scope.StudentID, resolver: resolver, boundaries: boundaries}
	return r.WithContext(context.WithValue(r.Context(), authorizedBoundariesKey{}, value))
}

func authorizedRequestBoundariesForScope(ctx context.Context, scope AccessScope, resolver ResourceBoundaryResolver) requestBoundaries {
	value, ok := ctx.Value(authorizedBoundariesKey{}).(authorizedBoundaries)
	if !ok || value.tenantID != scope.TenantID || value.actorID != scope.ActorID || value.studentID != scope.StudentID {
		return nil
	}
	// 自定义解析器可以使用另一套资源来源。只有能确认是同一解析器时才复用结果。
	if !reflect.ValueOf(resolver).Comparable() || value.resolver != resolver {
		return nil
	}
	return value.boundaries
}

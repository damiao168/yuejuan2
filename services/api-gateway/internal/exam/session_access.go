package exam

import "edugrade-enterprise/services/api-gateway/internal/auth"

// 班级分派也会附带用于导航的学校 ID。只有整校管理授权才能省略逐班核对。
func canCreateSession(scope auth.AccessScope, input CreateSessionInput) bool {
	if !scopeAllowsRequestedGrade(scope, input.GradeID) ||
		!managementScopeAllowsRequestedClasses(scope, input.SchoolID, input.ClassIDs) {
		return false
	}
	for _, subject := range input.Subjects {
		if len(subject.ClassIDs) > 0 && !managementScopeAllowsRequestedClasses(scope, input.SchoolID, subject.ClassIDs) {
			return false
		}
	}
	return true
}

// 恢复返回整场考试。部分科目仍在授权范围内时，也不能把其余科目的班级一并返回。
func canRecoverSession(scope auth.AccessScope, session ExamSession) bool {
	if session.TenantID != scope.TenantID || !scopeAllowsRequestedGrade(scope, session.GradeID) {
		return false
	}
	if !scope.TenantWide && len(scope.SchoolIDs) > 0 && !scope.AllowsSchool(session.SchoolID) {
		return false
	}
	if len(session.Exams) == 0 {
		return managementSchoolWide(scope, session.SchoolID)
	}
	for _, child := range session.Exams {
		if child.TenantID != session.TenantID || child.SchoolID != session.SchoolID ||
			!managementScopeAllowsRequestedClasses(scope, session.SchoolID, child.ClassIDs) {
			return false
		}
	}
	return true
}

// 首次创建、同键读取和修复后的 201 都要带上相同的父场次字段。
func (session *ExamSession) bindChild(child *Exam) {
	child.SessionID, child.SessionName, child.SessionGradeID = session.ID, session.Name, session.GradeID
}

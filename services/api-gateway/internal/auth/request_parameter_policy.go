package auth

import (
	"net/http"
	"slices"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

type delegatedRequestParameterPolicy struct {
	handler    string
	parameters map[string]string
}

const studentReportRoute = "GET /api/v1/students/{studentId}/reports/{examId}"

// 每个路径参数都记录资源边界或领域入口的校验依据，路由和入口由契约测试一起核对。
var delegatedRequestParameterPolicies = map[string]delegatedRequestParameterPolicy{
	"PATCH /api/v1/grades/{id}": {
		handler:    "ctx.modules.Identity.OrgHandler.UpdateGrade",
		parameters: map[string]string{"id": "年级所属学校管理范围，补丁只允许改名称和年级层级"},
	},
	"DELETE /api/v1/grades/{id}": {
		handler:    "ctx.modules.Identity.OrgHandler.DeleteGrade",
		parameters: map[string]string{"id": "年级所属学校管理范围，存储层锁定同校同届记录并检查班级"},
	},
	"PATCH /api/v1/classes/{id}": {
		handler:    "ctx.modules.Identity.OrgHandler.UpdateClass",
		parameters: map[string]string{"id": "班级所属学校管理范围，补丁只允许改名称和班级编码"},
	},
	"DELETE /api/v1/classes/{id}": {
		handler:    "ctx.modules.Identity.OrgHandler.DeleteClass",
		parameters: map[string]string{"id": "班级所属学校管理范围，删除事务检查学生及有效学籍"},
	},
	"POST /api/v1/students/{id}/account": {
		handler:    "ctx.modules.Identity.OrgHandler.OpenStudentAccount",
		parameters: map[string]string{"id": "当前学生的学校管理范围，账号开通时再检查名册状态和绑定"},
	},
	"PATCH /api/v1/students/{id}": {
		handler:    "ctx.modules.Identity.OrgHandler.UpdateStudent",
		parameters: map[string]string{"id": "当前学生的学校管理范围"},
	},
	"DELETE /api/v1/students/{id}": {
		handler:    "ctx.modules.Identity.OrgHandler.DeleteStudent",
		parameters: map[string]string{"id": "当前学生的学校管理范围，存储层复核停用和业务引用"},
	},
	"GET /api/v1/students/{id}/enrollments": {
		handler:    "ctx.modules.Identity.OrgHandler.ListStudentEnrollments",
		parameters: map[string]string{"id": "当前学生的学校读取范围，学籍按该学生查询"},
	},
	"PUT /api/v1/students/{id}/enrollment": {
		handler:    "ctx.modules.Identity.OrgHandler.TransferStudent",
		parameters: map[string]string{"id": "当前学生的学校管理范围，目标班级另行校验"},
	},
	"GET /api/v1/students/{studentId}/exams/{examId}/grade": {
		handler: "ctx.modules.Release.ScoreHandler.GetStudentGrade",
		parameters: map[string]string{
			"studentId": "校验学生范围；学生身份还须和成绩所属账号一致",
			"examId":    "校验考试范围，只读取指定学生在该考试的已发布成绩",
		},
	},
	studentReportRoute: {
		handler: "ctx.modules.Release.ReportHandler.StudentReport",
		parameters: map[string]string{
			"studentId": "校验学生范围；学生身份只读取本人报告",
			"examId":    "教职工另查考试范围；学生按该考试中本人的已发布快照读取",
		},
	},
	"GET /api/v1/files/{id}": {
		handler:    "ctx.modules.Exam.FileHandler.Get",
		parameters: map[string]string{"id": "文件边界和文件存储按认证租户与当前学校或考试范围读取"},
	},
	"GET /api/v1/files/{id}/download": {
		handler:    "ctx.modules.Exam.FileHandler.Download",
		parameters: map[string]string{"id": "普通下载按文件读取范围处理，Worker 下载先核对任务租约和该任务授权的文件 ID"},
	},
	"DELETE /api/v1/files/{id}": {
		handler:    "ctx.modules.Exam.FileHandler.Delete",
		parameters: map[string]string{"id": "按当前文件管理范围核验归属，再由存储层校验修订和引用"},
	},
	"GET /api/v1/exam-management/{kind}/{id}": {
		handler: "ctx.modules.Exam.ExamHandler.GetManagementExam",
		parameters: map[string]string{
			"kind": "managementExamLocked/loadManagementExamTx 只接受 session 或 standalone",
			"id":   "读取当前认证租户内的场次或单科，只返回领域子科读取范围允许的内容",
		},
	},
	"PATCH /api/v1/exam-management/{kind}/{id}": {
		handler: "ctx.modules.Exam.ExamHandler.UpdateManagementExam",
		parameters: map[string]string{
			"kind": "managementExamLocked/loadManagementExamTx 校验场次或历史单科类型",
			"id":   "按当前租户及子科范围加载对象，CanManage 要求拥有全部子科的管理权",
		},
	},
	"GET /api/v1/exam-management/{kind}/{id}/archive-check": {
		handler: "ctx.modules.Exam.ExamHandler.CheckManagementArchive",
		parameters: map[string]string{
			"kind": "CheckManagementArchive 通过领域加载器校验 session 或 standalone",
			"id":   "归档检查先按当前租户及子科范围加载对象，再计算阻断原因",
		},
	},
	"POST /api/v1/exam-management/{kind}/{id}/archive": {
		handler: "ctx.modules.Exam.ExamHandler.ArchiveManagementExam",
		parameters: map[string]string{
			"kind": "归档事务通过领域加载器校验 session 或 standalone",
			"id":   "归档前按当前租户重新加载，并要求 CanManage 覆盖全部子科",
		},
	},
	"POST /api/v1/exam-management/{kind}/{id}/restore": {
		handler: "ctx.modules.Exam.ExamHandler.RestoreManagementExam",
		parameters: map[string]string{
			"kind": "恢复事务通过领域加载器校验 session 或 standalone",
			"id":   "恢复前按当前租户重新加载，并要求 CanManage 覆盖全部子科",
		},
	},
	"GET /api/v1/exam-management/commands/{commandID}": {
		handler: "ctx.modules.Exam.ExamHandler.RecoverManagementArchiveCommand",
		parameters: map[string]string{
			"commandID": "回执按认证租户、当前 actor 和命令键读取；返回前重新检查当前对象的 CanManage",
		},
	},
	"GET /api/v1/exam-sessions/commands/{commandId}": {
		handler: "ctx.modules.Exam.ExamHandler.RecoverExamSessionCommand",
		parameters: map[string]string{
			"commandId": "回执按认证租户、当前创建者和命令键读取；成功结果还检查当前年级及学校范围",
		},
	},
	"GET /api/v1/audit-log-exports/{exportId}": {
		handler: "ctx.modules.AuditExports.status",
		parameters: map[string]string{
			"exportId": "按当前认证租户、actor 和审计学校范围读取该审计导出",
		},
	},
	"GET /api/v1/audit-log-exports/{exportId}/download": {
		handler: "ctx.modules.AuditExports.download",
		parameters: map[string]string{
			"exportId": "核验当前授权范围与作业归属后，只读取该作业发布且未过期的私有对象",
		},
	},
	"POST /api/v1/exams/{examId}/report-exports": {
		handler: "ctx.modules.ReportExports.submit",
		parameters: map[string]string{
			"examId": "首次下单前检查当前考试管理范围及归档，事务内冻结发布版本",
		},
	},
	"GET /api/v1/exams/{examId}/report-exports/{exportId}": {
		handler: "ctx.modules.ReportExports.status",
		parameters: map[string]string{
			"examId":   "当前考试管理范围",
			"exportId": "已认证租户、本人及同一考试的报表作业",
		},
	},
	"GET /api/v1/exams/{examId}/report-exports/{exportId}/download": {
		handler: "ctx.modules.ReportExports.download",
		parameters: map[string]string{
			"examId":   "当前考试管理范围",
			"exportId": "已认证租户、本人及同一考试的未过期报表产物",
		},
	},
	"POST /api/v1/exams/{examId}/score-release-exports": {
		handler:    "ctx.modules.FormalScoreExports.submit",
		parameters: map[string]string{"examId": "检查当前学校成绩管理范围，在提交事务中固定本场各科发布版本"},
	},
	"GET /api/v1/exams/{examId}/score-release-exports/{exportId}": {
		handler: "ctx.modules.FormalScoreExports.status",
		parameters: map[string]string{
			"examId":   "重新检查工作簿冻结的学校及当前考试管理范围",
			"exportId": "只读取当前租户、本人和同一考试的正式成绩工作簿作业",
		},
	},
	"GET /api/v1/exams/{examId}/score-release-exports/{exportId}/download": {
		handler: "ctx.modules.FormalScoreExports.download",
		parameters: map[string]string{
			"examId":   "重新检查工作簿冻结的学校及当前考试管理范围",
			"exportId": "只提供本人在该考试生成的未过期正式成绩工作簿",
		},
	},
	"POST /api/v1/answer-sheet-print-batches/{id}/package-jobs": {
		handler:    "ctx.modules.PrintPackages.submit",
		parameters: map[string]string{"id": "提交前校验打印批次所属考试的当前管理范围及归档状态"},
	},
	"GET /api/v1/answer-sheet-print-batches/{id}/package-jobs/{exportId}": {
		handler: "ctx.modules.PrintPackages.status",
		parameters: map[string]string{
			"id": "按打印批次校验学校管理范围和当前台账版本", "exportId": "只读取当前租户、本人和同一批次的打印作业",
		},
	},
	"GET /api/v1/answer-sheet-print-batches/{id}/package-jobs/{exportId}/download": {
		handler: "ctx.modules.PrintPackages.download",
		parameters: map[string]string{
			"id": "重新核对批次当前台账和考试管理范围", "exportId": "只提供本人在该批次生成的未过期私有 PDF",
		},
	},
}

// RequireDeclaredRequestParameters 供已由领域守卫检查具体对象的入口使用。
// 参数声明须先核验，随后仍由调用方检查用户权限或任务租约。
func RequireDeclaredRequestParameters(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !requestParameterPolicyAllows(r) {
			writeUndeclaredRequestParameters(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireMuxRouteParameters 核对匹配的生产模式，连独立认证链和领域入口也必须声明变量。
// 仍由 mux 设置路径值并分派。路由声明本身不替代对象、身份或任务租约检查。
func RequireMuxRouteParameters(mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, r.Pattern = mux.Handler(r)
		if !RouteParametersDeclared(r.Pattern) {
			writeUndeclaredRequestParameters(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeUndeclaredRequestParameters(w http.ResponseWriter, r *http.Request) {
	httpx.Error(w, r, http.StatusForbidden, "access_scope_forbidden", "path parameter authorization is not declared")
}

func requestParameterPolicyAllows(r *http.Request) bool {
	return RouteParametersDeclared(r.Pattern)
}

// RouteParametersDeclared 核对 ServeMux 命中的模式，供运行时门禁和生产路由契约共用。
// 领域参数只能由精确的方法和模式豁免；通用解析器逐个检查资源段和变量名。
func RouteParametersDeclared(pattern string) bool {
	if !strings.Contains(pattern, "{") {
		return true
	}
	parameters := requestPatternParameters(pattern)
	if len(parameters) == 0 {
		return true
	}
	policy, reviewed := delegatedRequestParameterPolicies[pattern]
	if reviewedRequestParameterFamily(pattern) && (!reviewed || len(parameters) != len(policy.parameters)) {
		return false
	}
	if reviewed && policy.handler == "" {
		return false
	}
	parts := strings.Split(pattern, "/")
	_, path, _ := strings.Cut(pattern, " ")
	internal := strings.HasPrefix(path, "/api/v1/internal/")
	for i, part := range parts {
		parameter := requestParameterName(part)
		if parameter == "" {
			continue
		}
		if routeParameterDelegated(pattern, parameter) {
			continue
		}
		if internal || i == 0 || routeResourceParameter(parts[i-1], part) == "" {
			return false
		}
	}
	return true
}

// RouteNeedsResourceBoundary 供路由装配测试检查通用参数是否经过对象守卫。
// 已声明领域校验的参数由对应入口处理，即使变量名恰好也能被通用解析器识别。
func RouteNeedsResourceBoundary(pattern string) bool {
	parts := strings.Split(pattern, "/")
	for i := 1; i < len(parts); i++ {
		if routeResourceParameter(parts[i-1], parts[i]) != "" && !routeParameterDelegated(pattern, requestParameterName(parts[i])) {
			return true
		}
	}
	return false
}

func routeParameterDelegated(pattern, parameter string) bool {
	return delegatedRequestParameterPolicies[pattern].parameters[parameter] != "" || additionalRouteParameterPolicies[pattern][parameter] != ""
}

func routeResourceParameter(segment, part string) string {
	parameter := requestParameterName(part)
	if parameter == "" || strings.HasSuffix(part, "...}") {
		return ""
	}
	if names, named := namedResourceParameters[segment]; named {
		if !slices.Contains(names, parameter) {
			return ""
		}
	} else if parameter != "id" {
		return ""
	}
	return resourceSegmentTypes[segment]
}

// 不同名称只在同一资源段有意义。改名必须同步确认处理器读取的 PathValue。
var namedResourceParameters = map[string][]string{
	"exams": {"id", "examId"}, "questions": {"id", "questionId"}, "students": {"id", "studentId"},
	"annotations": {"annotationId"}, "answer-groups": {"groupId"}, "backmark-batches": {"batchId"},
	"backmark-items": {"itemId"}, "math-answer-segments": {"segmentId"}, "math-understanding": {"artifactId"},
	"regrade-items": {"itemId"}, "regrade-jobs": {"jobId"}, "release-gate-evidence": {"evidenceId"},
	"release-gate-waivers": {"waiverId"}, "scoring-runs": {"runId"}, "subjective-grading-batches": {"batchId"},
}

func reviewedRequestParameterFamily(pattern string) bool {
	fields := strings.Fields(pattern)
	if len(fields) == 0 {
		return false
	}
	path := fields[len(fields)-1]
	parts := strings.Split(strings.TrimPrefix(path, "/api/v1/exams/"), "/")
	printParts := strings.Split(strings.TrimPrefix(path, "/api/v1/answer-sheet-print-batches/"), "/")
	return strings.HasPrefix(path, "/api/v1/exam-management/") || strings.HasPrefix(path, "/api/v1/exam-sessions/") ||
		strings.HasPrefix(path, "/api/v1/audit-log-exports/") || strings.HasPrefix(path, "/api/v1/files/") ||
		strings.HasPrefix(path, "/api/v1/students/") || strings.HasPrefix(path, "/api/v1/grades/") || strings.HasPrefix(path, "/api/v1/classes/") ||
		(strings.HasPrefix(path, "/api/v1/exams/") && len(parts) >= 2 && (parts[1] == "report-exports" || parts[1] == "score-release-exports")) ||
		(strings.HasPrefix(path, "/api/v1/answer-sheet-print-batches/") && len(printParts) >= 2 && printParts[1] == "package-jobs")
}

func requestPatternParameters(pattern string) []string {
	var parameters []string
	for _, part := range strings.Split(pattern, "/") {
		if parameter := requestParameterName(part); parameter != "" {
			parameters = append(parameters, parameter)
		}
	}
	return parameters
}

func requestParameterName(part string) string {
	if len(part) < 3 || part[0] != '{' || part[len(part)-1] != '}' || part == "{$}" {
		return ""
	}
	return strings.TrimSuffix(part[1:len(part)-1], "...")
}

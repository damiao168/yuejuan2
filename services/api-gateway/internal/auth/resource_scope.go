package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"github.com/google/uuid"
)

var ErrResourceBoundaryNotFound = errors.New("resource boundary not found")

type ResourceBoundary struct {
	ResourceType string
	ResourceID   string
	TenantID     string
	SchoolID     string
	GradeID      string
	ClassIDs     []string
	ExamID       string
	StudentID    string
	SubmissionID string
	AssignedTo   string
	// 仲裁收据绑定双评会话和题段。其它资源不填这两列，保留已有 v2 指纹。
	DoubleMarkSessionID string `json:",omitempty"`
	AnswerSegmentID     string `json:",omitempty"`
	// 提交状态决定只回放还是允许执行，不参与请求指纹。
	TaskStatus string `json:"-"`
}

type ResourceBoundaryResolver interface {
	ResolveResourceBoundary(ctx context.Context, scope AccessScope, resourceType, resourceID string) (ResourceBoundary, error)
}

type ReviewTaskManagementBoundaryResolver interface {
	ResolveReviewTaskManagementBoundaries(ctx context.Context, scope AccessScope, taskIDs []string) (map[string]ResourceBoundary, error)
}

// AllowsManagedResourceBoundary 用于整校业务管理，不能用考试可见或具体任务分派代替管理授权。
func AllowsManagedResourceBoundary(scope AccessScope, boundary ResourceBoundary) bool {
	return boundary.TenantID != "" && boundary.TenantID == scope.TenantID && scope.ManagesSchool(boundary.SchoolID)
}

// SubmittedReviewTaskReader 核验本人已提交的评分事实，只供任务只读路由使用。
// 历史任务不加入活动分派或 submission 作用域，避免回看权限扩散为写入或其他答卷访问权。
type SubmittedReviewTaskReader interface {
	CanReadSubmittedReviewTask(context.Context, string, string, string) (bool, error)
}

func AllowsResourceBoundary(scope AccessScope, boundary ResourceBoundary) bool {
	if strings.TrimSpace(boundary.TenantID) == "" || boundary.TenantID != scope.TenantID {
		return false
	}
	// 学校管理员即使兼任阅卷或持有旧外校任务白名单，也不能读取校外考试、答卷或图像。
	// 先判断学校再进入个人分派和显式资源分支，避免后者重新放宽范围。
	if scope.RestrictsToManagedSchools() && (boundary.SchoolID != "" || boundary.ExamID != "") && !scope.ManagesSchool(boundary.SchoolID) {
		return false
	}
	if allowed, decided := allowsSpecialBoundary(scope, boundary); decided {
		return allowed
	}
	if allowed, decided := allowsAssignedTaskBoundary(scope, boundary); decided {
		return allowed
	}
	if allowsExplicitResourceBoundary(scope, boundary) {
		return true
	}
	if requiresAssignedBoundary(boundary.ResourceType) && !scope.managesSchool(boundary.SchoolID) {
		return false
	}
	if boundary.StudentID != "" && scope.StudentID != "" && boundary.StudentID == scope.StudentID {
		return true
	}
	// 普通阅卷人员可按外校任务读取材料，同场其他答卷仍须具体分派；学校管理员已在上方受本校限制。
	if scope.AssignedOnly && !scope.managesSchool(boundary.SchoolID) && isSubmissionDescendant(boundary.ResourceType) {
		return false
	}
	return allowsOrganizationBoundary(scope, boundary)
}

func allowsSpecialBoundary(scope AccessScope, boundary ResourceBoundary) (allowed, decided bool) {
	if scope.syntheticUnbounded {
		return true, true
	}
	// 隐藏种子任务必须先校验具体分派，租户或学校级管理权限不能跳过这条规则。
	if boundary.ResourceType == "seed_task" {
		return scope.ActorID != "" && boundary.AssignedTo == scope.ActorID, true
	}
	if scope.IsPlatform || scope.TenantWide {
		return true, true
	}
	return false, false
}

// decided 表示已按任务规则得出最终结论，拒绝后不能继续尝试考试或组织关系。
func allowsAssignedTaskBoundary(scope AccessScope, boundary ResourceBoundary) (allowed, decided bool) {
	switch boundary.ResourceType {
	case "review_task":
		if scope.AllowsReviewTask(boundary.ResourceID) {
			return boundary.AssignedTo == scope.ActorID, true
		}
		return false, !scope.managesSchool(boundary.SchoolID)
	case "arbitration_task":
		if scope.AllowsArbitrationTask(boundary.ResourceID) {
			return boundary.AssignedTo == scope.ActorID, true
		}
		return false, !scope.managesSchool(boundary.SchoolID)
	case "appeal", "question_appeal":
		// 申诉分派只授权这条申诉，不把整场考试或答卷加入教师范围；同场其它任务也不能替代它。
		if scope.ActorID != "" && boundary.AssignedTo == scope.ActorID {
			return true, true
		}
		// 学生查看本人的申诉沿用本人边界，不能因申诉已派给教师而失去查询权。
		if scope.StudentID != "" && boundary.StudentID == scope.StudentID {
			return true, true
		}
		return false, scope.AssignedOnly && !scope.managesSchool(boundary.SchoolID)
	default:
		return false, false
	}
}

func allowsExplicitResourceBoundary(scope AccessScope, boundary ResourceBoundary) bool {
	if boundary.SubmissionID != "" && scope.AllowsSubmission(boundary.SubmissionID) {
		return true
	}
	if boundary.ResourceType == "file_asset" && scope.AllowsFile(boundary.ResourceID) {
		return true
	}
	if boundary.ResourceType == "student" && scope.AllowsStudent(boundary.ResourceID) {
		return true
	}
	if boundary.ResourceType == "review_annotation" && boundary.AssignedTo == scope.ActorID && scope.AllowsSubmission(boundary.SubmissionID) {
		return true
	}
	if (boundary.ResourceType == "backmark_item" || boundary.ResourceType == "regrade_item") && boundary.AssignedTo == scope.ActorID {
		return true
	}
	return false
}

func requiresAssignedBoundary(resourceType string) bool {
	switch resourceType {
	case "review_annotation", "backmark_item", "regrade_item":
		return true
	default:
		return false
	}
}

func allowsOrganizationBoundary(scope AccessScope, boundary ResourceBoundary) bool {
	if boundary.ExamID != "" && scope.AllowsExam(boundary.ExamID) {
		return true
	}
	// 班级角色继承的学校、年级 ID 仅供组织导航，不能据此读取其他班级的对象。
	if boundary.SchoolID != "" && scope.AllowsSchool(boundary.SchoolID) && (scope.managesSchool(boundary.SchoolID) || boundary.ResourceType == "" || boundary.ResourceType == "school") {
		return true
	}
	if boundary.GradeID != "" && scope.AllowsGrade(boundary.GradeID) && (scope.managesSchool(boundary.SchoolID) || boundary.ResourceType == "" || boundary.ResourceType == "grade") {
		return true
	}
	for _, classID := range boundary.ClassIDs {
		if scope.AllowsClass(classID) {
			return true
		}
	}
	return false
}

func isSubmissionDescendant(resourceType string) bool {
	switch resourceType {
	case "submission", "submission_page", "answer_segment", "file_asset", "capture_page", "page_registration_run", "page_registration_correction", "review_annotation", "ai_grade", "ocr_task", "math_understanding", "ai_human_disagreement", "backmark_item", "regrade_item":
		return true
	default:
		return false
	}
}

var resourceSegmentTypes = map[string]string{
	"exams": "exam", "questions": "question", "papers": "exam_paper", "paper-imports": "paper_import",
	"answer-sheet-templates": "answer_sheet_template", "answer-sheet-print-batches": "answer_sheet_print_batch",
	"answer-sheet-print-sheets": "answer_sheet_print_sheet", "files": "file_asset", "submissions": "submission",
	"submission-pages": "submission_page", "capture-batches": "capture_batch", "capture-files": "capture_file", "capture-pages": "capture_page",
	"page-registration-runs": "page_registration_run", "page-registration-corrections": "page_registration_correction",
	"answer-segments": "answer_segment", "review-tasks": "review_task", "arbitration-tasks": "arbitration_task",
	"double-mark-sessions": "double_mark_session", "scoring-rules": "scoring_rule", "scoring-runs": "scoring_run",
	"students": "student", "appeals": "appeal", "question-appeals": "question_appeal", "score-releases": "score_release",
	"classes": "school_class", "grades": "grade", "ocr-tasks": "ocr_task", "omr-calibrations": "omr_calibration",
	"ai-grades": "ai_grade", "subjective-grading-batches": "subjective_grading_batch",
	"annotations": "review_annotation", "orchestrations": "orchestration_run", "agent-tasks": "agent_task",
	"answer-groups": "answer_group", "backmark-batches": "backmark_batch", "backmark-items": "backmark_item",
	"calibration-sessions": "grader_calibration_session", "gold-papers": "gold_paper",
	"grading-quality-incidents": "grading_quality_incident", "exceptions": "processing_exception",
	"regrade-jobs": "regrade_job", "regrade-items": "regrade_item", "release-gate-evidence": "release_gate_evidence",
	"release-gate-waivers": "release_gate_waiver", "uploads": "capture_upload", "math-answer-segments": "answer_segment",
	"math-understanding": "math_understanding", "ai-human-disagreements": "ai_human_disagreement",
}

// RequireRequestResourceBoundary 逐个核对路径变量的声明，再解析通用对象的边界。
// 领域委托的参数由具体入口检查，工作器内部路由由任务能力约束。
func RequireRequestResourceBoundary(resolver ResourceBoundaryResolver) func(http.Handler) http.Handler {
	return requireRequestResourceBoundary(resolver, "")
}

// RequireReviewSubmissionBoundary 只供阅卷提交路由使用。下游幂等层须处理仅允许重放的授权，不能直接调用写入处理器。
func RequireReviewSubmissionBoundary(resolver ResourceBoundaryResolver) func(http.Handler) http.Handler {
	return requireRequestResourceBoundary(resolver, "review_task")
}

// RequireArbitrationSubmissionBoundary 只供仲裁提交入口使用。已提交任务仅允许下游幂等层查本人终分回执。
func RequireArbitrationSubmissionBoundary(resolver ResourceBoundaryResolver) func(http.Handler) http.Handler {
	return requireRequestResourceBoundary(resolver, "arbitration_task")
}

func requireRequestResourceBoundary(resolver ResourceBoundaryResolver, submissionType string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !requestParameterPolicyAllows(r) {
				writeUndeclaredRequestParameters(w, r)
				return
			}
			if resolver == nil || strings.HasPrefix(r.URL.Path, "/api/v1/internal/") {
				next.ServeHTTP(w, r)
				return
			}
			scope, ok := AccessScopeFromContext(r.Context())
			if !ok {
				httpx.Error(w, r, http.StatusForbidden, "access_scope_forbidden", "resource is outside the current data access scope")
				return
			}
			boundaries, submission, ok := checkRequestResourceBoundaries(resolver, w, r, scope, submissionType)
			if !ok {
				return
			}
			if submission.boundary.ResourceID != "" {
				r = r.WithContext(context.WithValue(r.Context(), taskSubmissionBoundaryKey{}, submission))
			}
			next.ServeHTTP(w, withAuthorizedRequestBoundaries(r, scope, resolver, boundaries))
		})
	}
}

func checkRequestResourceBoundaries(resolver ResourceBoundaryResolver, w http.ResponseWriter, r *http.Request, scope AccessScope, submissionType string) (requestBoundaries, taskSubmissionBoundary, bool) {
	targets := requestBoundaryTargets(r)
	var submission taskSubmissionBoundary
	if len(targets) == 0 {
		return nil, submission, true
	}
	previous := authorizedRequestBoundariesForScope(r.Context(), scope, resolver)
	boundaries := make(requestBoundaries, len(targets))
	for _, target := range targets {
		if _, exists := boundaries[target]; exists {
			continue
		}
		boundary, found := previous[target]
		var err error
		if !found {
			boundary, err = resolver.ResolveResourceBoundary(r.Context(), scope, target.resourceType, target.resourceID)
		}
		if errors.Is(err, ErrResourceBoundaryNotFound) {
			httpx.Error(w, r, http.StatusNotFound, "resource_not_found", "resource not found")
			return nil, submission, false
		}
		if err != nil {
			httpx.Error(w, r, http.StatusInternalServerError, "resource_scope_lookup_failed", "failed to resolve resource data scope")
			return nil, submission, false
		}
		// 归属可复用，普通读取、管理写入与阅卷提交的权限仍各自判断。
		allowed := AllowsResourceBoundary(scope, boundary)
		if requestNeedsManagement(r, boundary) {
			allowed = AllowsManagedResourceBoundary(scope, boundary)
		}
		if submissionType != "" && boundary.ResourceType == submissionType && !scope.syntheticUnbounded {
			submission, allowed, err = authorizeTaskSubmission(resolver, r, scope, boundary, allowed)
		} else if !allowed {
			allowed, err = allowsSubmittedReviewTaskRead(resolver, r, scope, boundary)
		}
		if err != nil {
			httpx.Error(w, r, http.StatusInternalServerError, "resource_scope_lookup_failed", "failed to resolve resource data scope")
			return nil, submission, false
		}
		if !allowed {
			httpx.Error(w, r, http.StatusForbidden, "access_scope_forbidden", "resource is outside the current data access scope")
			return nil, submission, false
		}
		// 先检查访问权限再读取归档事实，不能向越权请求泄露考试是否已归档。
		if !checkExamArchiveBoundary(resolver, w, r, scope, boundary) {
			return nil, submission, false
		}
		boundaries[target] = boundary
	}
	return boundaries, submission, true
}

func allowsSubmittedReviewTaskRead(resolver ResourceBoundaryResolver, r *http.Request, scope AccessScope, boundary ResourceBoundary) (bool, error) {
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) || boundary.ResourceType != "review_task" ||
		boundary.TenantID != scope.TenantID || scope.ActorID == "" || boundary.AssignedTo != scope.ActorID ||
		(scope.RestrictsToManagedSchools() && !scope.ManagesSchool(boundary.SchoolID)) {
		return false, nil
	}
	reader, supported := resolver.(SubmittedReviewTaskReader)
	if !supported {
		return false, nil
	}
	return reader.CanReadSubmittedReviewTask(r.Context(), scope.TenantID, boundary.ResourceID, scope.ActorID)
}

// 本人阅卷、校准、仲裁和申诉处理有独立分派边界；其余对象写操作必须管理所属学校。
func requestNeedsManagement(r *http.Request, boundary ResourceBoundary) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return false
	}
	// 学生申诉只作用于本人已发布成绩，不能要求学生持有整校管理权限。
	if strings.HasPrefix(r.URL.Path, "/api/v1/student/") {
		return false
	}
	// 阅卷员可以从已分派的考试开启本人校准。替他人开启由处理器检查考试和题目的管理边界。
	if r.Pattern == "POST /api/v1/exams/{examId}/questions/{questionId}/calibration-sessions" &&
		(boundary.ResourceType == "exam" || boundary.ResourceType == "question") {
		return false
	}
	switch boundary.ResourceType {
	case "review_task", "arbitration_task", "review_annotation", "backmark_item", "regrade_item", "appeal", "seed_task", "grader_calibration_session":
		return false
	case "question_appeal":
		// 教师只能维护分派给本人的独立意见和私有草稿；分派、裁定等操作仍要求学校管理权。
		return !strings.HasSuffix(r.URL.Path, "/review-opinion") && !strings.HasSuffix(r.URL.Path, "/private-draft")
	default:
		return true
	}
}

// RequireManagedRequestResourceBoundary 为管理型读取和写入复用学校边界，不改变普通教学读取规则。
func RequireManagedRequestResourceBoundary(resolver ResourceBoundaryResolver) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !requestParameterPolicyAllows(r) {
				writeUndeclaredRequestParameters(w, r)
				return
			}
			scope, ok := AccessScopeFromContext(r.Context())
			if !ok || resolver == nil {
				httpx.Error(w, r, http.StatusForbidden, "access_scope_forbidden", "management scope is required")
				return
			}
			previous := authorizedRequestBoundariesForScope(r.Context(), scope, resolver)
			targets := requestBoundaryTargets(r)
			var boundaries requestBoundaries
			if len(targets) > 0 {
				boundaries = make(requestBoundaries, len(targets))
			}
			for _, target := range targets {
				if _, exists := boundaries[target]; exists {
					continue
				}
				boundary, found := previous[target]
				var err error
				if !found {
					boundary, err = resolver.ResolveResourceBoundary(r.Context(), scope, target.resourceType, target.resourceID)
				}
				// 复用的是归属查询结果；管理权限仍按当前范围单独判断。
				if err != nil || !AllowsManagedResourceBoundary(scope, boundary) {
					httpx.Error(w, r, http.StatusForbidden, "access_scope_forbidden", "resource is outside the current management scope")
					return
				}
				boundaries[target] = boundary
			}
			next.ServeHTTP(w, withAuthorizedRequestBoundaries(r, scope, resolver, boundaries))
		})
	}
}

type requestBoundaryTarget struct{ resourceType, resourceID string }

func requestBoundaryTargets(r *http.Request) []requestBoundaryTarget {
	pattern := r.Pattern
	if fields := strings.Fields(pattern); len(fields) > 1 {
		pattern = fields[len(fields)-1]
	}
	patternParts := strings.Split(strings.Trim(pattern, "/"), "/")
	out := []requestBoundaryTarget{}
	for index, part := range patternParts {
		if index == 0 {
			continue
		}
		param := requestParameterName(part)
		resourceType := routeResourceParameter(patternParts[index-1], part)
		if r.Pattern == studentReportRoute && param == "examId" {
			// 学生转校后，教职工读取报告仍需属于原考试的读取范围。学生自己的已发布历史由报告入口校验。
			user, _ := UserFromContext(r.Context())
			if HasPermission(user, "report:read") {
				resourceType = "exam"
			}
		}
		if resourceType == "" {
			continue
		}
		if id := strings.TrimSpace(r.PathValue(param)); id != "" {
			out = append(out, requestBoundaryTarget{resourceType: resourceType, resourceID: id})
		}
	}
	return out
}

func (s *PostgresStore) ResolveResourceBoundary(ctx context.Context, scope AccessScope, resourceType, resourceID string) (ResourceBoundary, error) {
	if _, err := uuid.Parse(strings.TrimSpace(resourceID)); err != nil {
		return ResourceBoundary{}, ErrResourceBoundaryNotFound
	}
	query := resourceBoundaryQuery(resourceType)
	if query == "" {
		return ResourceBoundary{}, ErrResourceBoundaryNotFound
	}
	boundary := ResourceBoundary{ResourceType: resourceType, ResourceID: resourceID}
	args := []any{scope.TenantID, resourceID}
	if strings.Contains(query, "$3") {
		// 旧授权只匹配规范 UUID 文本。空值和非规范值不能取得学生关系，但仍需解析考试的学校和班级。
		var studentID any
		if db.IsCanonicalUUID(scope.StudentID) {
			studentID = scope.StudentID
		}
		args = append(args, studentID)
	}
	fields := []any{
		&boundary.TenantID, &boundary.SchoolID, &boundary.GradeID, pqArray(&boundary.ClassIDs),
		&boundary.ExamID, &boundary.StudentID, &boundary.SubmissionID, &boundary.AssignedTo,
	}
	if resourceType == "review_task" || resourceType == "arbitration_task" {
		fields = append(fields, &boundary.TaskStatus)
	}
	if resourceType == "arbitration_task" {
		fields = append(fields, &boundary.DoubleMarkSessionID, &boundary.AnswerSegmentID)
	}
	err := s.db.QueryRowContext(ctx, query, args...).Scan(fields...)
	if errors.Is(err, sql.ErrNoRows) && resourceType == "review_task" {
		boundary.ResourceType = "seed_task"
		err = s.db.QueryRowContext(ctx, `SELECT st.tenant_id::text,e.school_id::text,''::text,
COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),
st.exam_id::text,''::text,''::text,st.grader_id::text
FROM seed_task st JOIN exam e ON e.tenant_id=st.tenant_id AND e.id=st.exam_id AND e.deleted_at IS NULL
LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL
WHERE st.tenant_id=$1::uuid AND st.id=$2::uuid GROUP BY st.id,e.id`, scope.TenantID, resourceID).Scan(
			&boundary.TenantID, &boundary.SchoolID, &boundary.GradeID, pqArray(&boundary.ClassIDs),
			&boundary.ExamID, &boundary.StudentID, &boundary.SubmissionID, &boundary.AssignedTo,
		)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ResourceBoundary{}, ErrResourceBoundaryNotFound
	}
	return boundary, err
}

// ResolveReviewTaskManagementBoundaries 提供管理门禁所需的租户和考试学校。普通任务优先，
// 仅在普通任务不存在时沿用单任务解析的暗样本查找规则。
func (s *PostgresStore) ResolveReviewTaskManagementBoundaries(ctx context.Context, scope AccessScope, taskIDs []string) (map[string]ResourceBoundary, error) {
	boundaries := make(map[string]ResourceBoundary, len(taskIDs))
	if len(taskIDs) == 0 {
		return boundaries, nil
	}
	for _, id := range taskIDs {
		if _, err := uuid.Parse(strings.TrimSpace(id)); err != nil {
			return nil, ErrResourceBoundaryNotFound
		}
	}
	rows, err := s.db.QueryContext(ctx, `
WITH requested AS (
  SELECT DISTINCT id, id::uuid AS task_id FROM unnest($2::text[]) AS ids(id)
), ordinary AS (
  SELECT r.id,t.tenant_id,e.school_id
  FROM requested r
  JOIN review_task t ON t.tenant_id=$1::uuid AND t.id=r.task_id AND t.deleted_at IS NULL
  JOIN exam e ON e.tenant_id=t.tenant_id AND e.id=t.exam_id
)
SELECT id,tenant_id::text,school_id::text FROM ordinary
UNION ALL
SELECT r.id,t.tenant_id::text,e.school_id::text
FROM requested r
JOIN seed_task t ON t.tenant_id=$1::uuid AND t.id=r.task_id
JOIN exam e ON e.tenant_id=t.tenant_id AND e.id=t.exam_id AND e.deleted_at IS NULL
WHERE NOT EXISTS (SELECT 1 FROM ordinary WHERE ordinary.id=r.id)
`, scope.TenantID, taskIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var boundary ResourceBoundary
		if err := rows.Scan(&boundary.ResourceID, &boundary.TenantID, &boundary.SchoolID); err != nil {
			return nil, err
		}
		boundaries[boundary.ResourceID] = boundary
	}
	return boundaries, rows.Err()
}

// 班级退出考试后，学生仍可凭本人的有效答卷通过考试边界。软删条件放在连接中，避免一并排除这类学生。
const examProjection = `e.tenant_id::text,COALESCE(e.school_id::text,''),''::text,
COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),e.id::text,
COALESCE((SELECT $3::uuid::text WHERE $3::uuid IS NOT NULL AND EXISTS(
  SELECT 1 FROM student st
  LEFT JOIN exam_class x ON x.tenant_id=st.tenant_id AND x.class_id=st.class_id AND x.exam_id=e.id AND x.deleted_at IS NULL
  WHERE st.tenant_id=e.tenant_id AND st.id=$3::uuid AND st.deleted_at IS NULL
    AND (x.id IS NOT NULL OR EXISTS(
      SELECT 1 FROM submission sx
      WHERE sx.tenant_id=e.tenant_id AND sx.exam_id=e.id AND sx.student_id=st.id AND sx.deleted_at IS NULL
    ))
)),''),''::text,''::text`

// 每个资源族保留独立查询，未知类型返回空串，由解析入口按资源不存在处理。
// 查询均使用认证租户作为 $1；考试材料还保留 $3 的学生关系校验。
func resourceBoundaryQuery(resourceType string) string {
	for _, query := range []func(string) string{
		examMaterialBoundaryQuery,
		submissionResourceBoundaryQuery,
		gradingResourceBoundaryQuery,
		organizationResourceBoundaryQuery,
		operationsResourceBoundaryQuery,
	} {
		if result := query(resourceType); result != "" {
			return result
		}
	}
	return ""
}

func examMaterialBoundaryQuery(resourceType string) string {
	switch resourceType {
	case "exam":
		return `SELECT ` + examProjection + ` FROM exam e LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE e.tenant_id=$1::uuid AND e.id=$2::uuid AND e.deleted_at IS NULL GROUP BY e.id`
	case "question":
		return `SELECT ` + examProjection + ` FROM question q JOIN exam e ON e.tenant_id=q.tenant_id AND e.id=q.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE q.tenant_id=$1::uuid AND q.id=$2::uuid AND q.deleted_at IS NULL GROUP BY e.id`
	case "exam_paper":
		return `SELECT ` + examProjection + ` FROM exam_paper p JOIN exam e ON e.tenant_id=p.tenant_id AND e.id=p.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE p.tenant_id=$1::uuid AND p.id=$2::uuid AND p.deleted_at IS NULL GROUP BY e.id`
	case "paper_import":
		return `SELECT ` + examProjection + ` FROM paper_import_job p JOIN exam e ON e.tenant_id=p.tenant_id AND e.id=p.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE p.tenant_id=$1::uuid AND p.id=$2::uuid AND p.deleted_at IS NULL GROUP BY e.id`
	case "answer_sheet_template":
		return `SELECT ` + examProjection + ` FROM answer_sheet_template t JOIN exam e ON e.tenant_id=t.tenant_id AND e.id=t.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE t.tenant_id=$1::uuid AND t.id=$2::uuid AND t.deleted_at IS NULL GROUP BY e.id`
	case "answer_sheet_print_batch":
		return `SELECT ` + examProjection + ` FROM answer_sheet_print_batch b JOIN exam e ON e.tenant_id=b.tenant_id AND e.id=b.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE b.tenant_id=$1::uuid AND b.id=$2::uuid GROUP BY e.id`
	case "answer_sheet_print_sheet":
		return `SELECT e.tenant_id::text,COALESCE(e.school_id::text,''),''::text,COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),e.id::text,s.student_id::text,''::text,''::text FROM answer_sheet_print_sheet s JOIN exam e ON e.tenant_id=s.tenant_id AND e.id=s.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE s.tenant_id=$1::uuid AND s.id=$2::uuid GROUP BY e.id,s.student_id`
	case "capture_batch":
		return `SELECT ` + examProjection + ` FROM capture_batch b JOIN exam e ON e.tenant_id=b.tenant_id AND e.id=b.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE b.tenant_id=$1::uuid AND b.id=$2::uuid AND b.deleted_at IS NULL GROUP BY e.id`
	case "capture_file":
		// 排除命令的幂等恢复仍需检查已排除文件所属考试；此边界查询不恢复文件下载或处理资格。
		return `SELECT ` + examProjection + ` FROM capture_file f JOIN capture_batch b ON b.tenant_id=f.tenant_id AND b.id=f.capture_batch_id JOIN exam e ON e.tenant_id=b.tenant_id AND e.id=b.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE f.tenant_id=$1::uuid AND f.id=$2::uuid AND b.deleted_at IS NULL AND e.deleted_at IS NULL GROUP BY e.id`
	case "omr_calibration":
		return `SELECT ` + examProjection + ` FROM omr_calibration_session c JOIN answer_sheet_template t ON t.tenant_id=c.tenant_id AND t.id=c.template_id JOIN exam e ON e.tenant_id=t.tenant_id AND e.id=t.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE c.tenant_id=$1::uuid AND c.id=$2::uuid AND c.deleted_at IS NULL GROUP BY e.id`
	default:
		return ""
	}
}

func submissionResourceBoundaryQuery(resourceType string) string {
	switch resourceType {
	case "file_asset":
		return `SELECT f.tenant_id::text,COALESCE(f.school_id::text,e.school_id::text,''),''::text,COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),COALESCE(e.id::text,''),COALESCE(sub.student_id::text,''),COALESCE(sub.id::text,''),''::text FROM file_asset f LEFT JOIN submission sub ON sub.tenant_id=f.tenant_id AND sub.id=f.submission_id LEFT JOIN exam e ON e.tenant_id=f.tenant_id AND e.id=COALESCE(f.exam_id,sub.exam_id) LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE f.tenant_id=$1::uuid AND f.id=$2::uuid AND f.deleted_at IS NULL GROUP BY f.id,e.id,sub.id`
	case "submission":
		return submissionBoundaryQuery(`s.id=$2::uuid`)
	case "submission_page":
		return submissionBoundaryQuery(`EXISTS(SELECT 1 FROM submission_page sp WHERE sp.tenant_id=s.tenant_id AND sp.submission_id=s.id AND sp.id=$2::uuid AND sp.deleted_at IS NULL)`)
	case "answer_segment":
		return submissionBoundaryQuery(`EXISTS(SELECT 1 FROM answer_segment seg WHERE seg.tenant_id=s.tenant_id AND seg.submission_id=s.id AND seg.id=$2::uuid AND seg.deleted_at IS NULL)`)
	case "capture_page":
		return capturePageBoundaryQuery(`cp.id=$2::uuid`)
	case "page_registration_run":
		return capturePageBoundaryQuery(`EXISTS(SELECT 1 FROM page_registration_run pr WHERE pr.tenant_id=cp.tenant_id AND pr.capture_page_id=cp.id AND pr.id=$2::uuid AND pr.deleted_at IS NULL)`)
	case "page_registration_correction":
		return capturePageBoundaryQuery(`EXISTS(SELECT 1 FROM page_registration_correction pc WHERE pc.tenant_id=cp.tenant_id AND pc.capture_page_id=cp.id AND pc.id=$2::uuid AND pc.deleted_at IS NULL)`)
	case "ocr_task":
		return submissionBoundaryQuery(`EXISTS(SELECT 1 FROM ocr_task ot WHERE ot.tenant_id=s.tenant_id AND ot.submission_id=s.id AND ot.id=$2::uuid AND ot.deleted_at IS NULL)`)
	case "ai_grade":
		return submissionBoundaryQuery(`EXISTS(SELECT 1 FROM ai_grade ag JOIN answer_segment aseg ON aseg.tenant_id=ag.tenant_id AND aseg.id=ag.answer_segment_id AND aseg.deleted_at IS NULL WHERE ag.tenant_id=s.tenant_id AND aseg.submission_id=s.id AND ag.id=$2::uuid AND ag.deleted_at IS NULL)`)
	case "math_understanding":
		return submissionBoundaryQuery(`EXISTS(SELECT 1 FROM math_understanding_artifact ma JOIN answer_segment aseg ON aseg.tenant_id=ma.tenant_id AND aseg.id=ma.answer_segment_id AND aseg.deleted_at IS NULL WHERE ma.tenant_id=s.tenant_id AND aseg.submission_id=s.id AND ma.id=$2::uuid)`)
	case "ai_human_disagreement":
		return submissionBoundaryQuery(`EXISTS(SELECT 1 FROM ai_human_disagreement d WHERE d.tenant_id=s.tenant_id AND d.submission_id=s.id AND d.id=$2::uuid)`)
	default:
		return ""
	}
}

func gradingResourceBoundaryQuery(resourceType string) string {
	switch resourceType {
	case "review_task":
		return taskBoundaryQuery("review_task", ",t.status")
	case "arbitration_task":
		return taskBoundaryQuery("arbitration_task", ",t.status,t.double_mark_session_id::text,t.answer_segment_id::text")
	case "double_mark_session":
		return examOwnedBoundaryQuery("double_mark_session")
	case "scoring_rule":
		return examOwnedBoundaryQuery("scoring_rule")
	case "scoring_run":
		return examOwnedBoundaryQuery("scoring_run")
	case "appeal":
		return `SELECT a.tenant_id::text,e.school_id::text,''::text,COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),a.exam_id::text,a.student_id::text,a.submission_id::text,COALESCE(a.assigned_to::text,'') FROM appeal a JOIN exam e ON e.tenant_id=a.tenant_id AND e.id=a.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE a.tenant_id=$1::uuid AND a.id=$2::uuid AND a.deleted_at IS NULL GROUP BY a.id,e.id`
	case "question_appeal":
		return `SELECT qa.tenant_id::text,e.school_id::text,''::text,COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),qa.exam_id::text,qa.student_id::text,qa.submission_id::text,COALESCE(qa.assigned_to::text,'') FROM question_appeal qa JOIN exam e ON e.tenant_id=qa.tenant_id AND e.id=qa.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE qa.tenant_id=$1::uuid AND qa.id=$2::uuid AND qa.deleted_at IS NULL GROUP BY qa.id,e.id`
	case "score_release":
		return examOwnedBoundaryQueryWithoutSoftDelete("score_release")
	case "subjective_grading_batch":
		// JSON 中只转换原本能匹配的规范 UUID。用 CASE 保护转换，避免异常历史值导致整批查询失败。
		return `SELECT MIN(b.tenant_id::text),MIN(e.school_id::text),''::text,
COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),
MIN(e.id::text),''::text,''::text,''::text
FROM subjective_grading_batch b
JOIN LATERAL jsonb_array_elements_text(b.segment_ids) ids(id) ON true
JOIN answer_segment seg ON seg.tenant_id=b.tenant_id AND seg.deleted_at IS NULL
  AND seg.id=CASE WHEN ids.id COLLATE "C" ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ids.id::uuid END
JOIN submission s ON s.tenant_id=seg.tenant_id AND s.id=seg.submission_id AND s.deleted_at IS NULL
JOIN exam e ON e.tenant_id=s.tenant_id AND e.id=s.exam_id AND e.deleted_at IS NULL
LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL
WHERE b.tenant_id=$1::uuid AND b.id=$2::uuid AND b.deleted_at IS NULL
GROUP BY b.id HAVING COUNT(DISTINCT e.id)=1`
	case "review_annotation":
		return `SELECT t.tenant_id::text,e.school_id::text,''::text,COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),t.exam_id::text,COALESCE(s.student_id::text,''),t.submission_id::text,COALESCE(t.assigned_to::text,'') FROM review_annotation a JOIN review_task t ON t.tenant_id=a.tenant_id AND t.id=a.review_task_id JOIN exam e ON e.tenant_id=t.tenant_id AND e.id=t.exam_id LEFT JOIN submission s ON s.tenant_id=t.tenant_id AND s.id=t.submission_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE a.tenant_id=$1::uuid AND a.id=$2::uuid AND a.deleted_at IS NULL AND t.deleted_at IS NULL GROUP BY a.id,t.id,e.id,s.id`
	case "answer_group":
		return examOwnedBoundaryQueryWithoutSoftDelete("answer_group")
	default:
		return ""
	}
}

func organizationResourceBoundaryQuery(resourceType string) string {
	switch resourceType {
	case "student":
		return `SELECT st.tenant_id::text,st.school_id::text,''::text,ARRAY[COALESCE(st.class_id::text,'')],''::text,st.id::text,''::text,''::text FROM student st WHERE st.tenant_id=$1::uuid AND st.id=$2::uuid AND st.deleted_at IS NULL`
	case "school_class":
		return `SELECT c.tenant_id::text,c.school_id::text,c.grade_id::text,ARRAY[c.id::text],''::text,''::text,''::text,''::text FROM school_class c WHERE c.tenant_id=$1::uuid AND c.id=$2::uuid AND c.deleted_at IS NULL`
	case "grade":
		return `SELECT g.tenant_id::text,g.school_id::text,g.id::text,'{}'::text[],''::text,''::text,''::text,''::text FROM grade g WHERE g.tenant_id=$1::uuid AND g.id=$2::uuid AND g.deleted_at IS NULL`
	default:
		return ""
	}
}

func operationsResourceBoundaryQuery(resourceType string) string {
	switch resourceType {
	case "orchestration_run":
		return orchestrationBoundaryQuery(`o.id=$2::uuid`)
	case "agent_task":
		return orchestrationBoundaryQuery(`EXISTS(SELECT 1 FROM agent_task at WHERE at.tenant_id=o.tenant_id AND at.orchestration_run_id=o.id AND at.id=$2::uuid AND at.deleted_at IS NULL)`)
	case "backmark_batch":
		return examOwnedBoundaryQueryWithoutSoftDelete("backmark_batch")
	case "backmark_item":
		return `SELECT i.tenant_id::text,e.school_id::text,''::text,COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),b.exam_id::text,COALESCE(s.student_id::text,''),COALESCE(t.submission_id::text,''),i.reassigned_to::text FROM backmark_item i JOIN backmark_batch b ON b.tenant_id=i.tenant_id AND b.id=i.batch_id JOIN review_task t ON t.tenant_id=i.tenant_id AND t.id=i.review_task_id LEFT JOIN submission s ON s.tenant_id=t.tenant_id AND s.id=t.submission_id JOIN exam e ON e.tenant_id=b.tenant_id AND e.id=b.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE i.tenant_id=$1::uuid AND i.id=$2::uuid GROUP BY i.id,b.id,t.id,s.id,e.id`
	case "grader_calibration_session":
		return examOwnedBoundaryQueryWithoutSoftDelete("grader_calibration_session")
	case "gold_paper":
		return examOwnedBoundaryQueryWithoutSoftDelete("grading_gold_paper")
	case "grading_quality_incident":
		return examOwnedBoundaryQueryWithoutSoftDelete("grading_quality_incident")
	case "processing_exception":
		return examOwnedBoundaryQueryWithoutSoftDelete("operational_exception")
	case "regrade_job":
		return examOwnedBoundaryQueryWithoutSoftDelete("regrade_job")
	case "regrade_item":
		return `SELECT i.tenant_id::text,e.school_id::text,''::text,COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),j.exam_id::text,COALESCE(s.student_id::text,''),i.submission_id::text,COALESCE(i.assigned_to::text,'') FROM regrade_item i JOIN regrade_job j ON j.tenant_id=i.tenant_id AND j.id=i.job_id JOIN submission s ON s.tenant_id=i.tenant_id AND s.id=i.submission_id JOIN exam e ON e.tenant_id=j.tenant_id AND e.id=j.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE i.tenant_id=$1::uuid AND i.id=$2::uuid GROUP BY i.id,j.id,s.id,e.id`
	case "release_gate_evidence":
		return examOwnedBoundaryQueryWithoutSoftDelete("release_gate_evidence")
	case "release_gate_waiver":
		return examOwnedBoundaryQueryWithoutSoftDelete("release_gate_waiver_request")
	case "capture_upload":
		return examOwnedBoundaryQueryWithoutSoftDelete("capture_upload_session")
	default:
		return ""
	}
}

func orchestrationBoundaryQuery(predicate string) string {
	return `WITH target AS (
SELECT o.id,o.tenant_id,
  CASE WHEN o.target_type='exam' THEN o.target_id ELSE s.exam_id END AS exam_id,
  s.id AS submission_id,s.student_id
FROM orchestration_run o
LEFT JOIN ocr_task ot ON o.target_type='ocr_task' AND ot.tenant_id=o.tenant_id AND ot.id=o.target_id AND ot.deleted_at IS NULL
LEFT JOIN answer_segment seg ON o.target_type='answer_segment' AND seg.tenant_id=o.tenant_id AND seg.id=o.target_id AND seg.deleted_at IS NULL
LEFT JOIN submission s ON s.tenant_id=o.tenant_id AND s.id=CASE
  WHEN o.target_type='submission' THEN o.target_id
  WHEN o.target_type='answer_segment' THEN seg.submission_id
  WHEN o.target_type='ocr_task' THEN ot.submission_id END AND s.deleted_at IS NULL
WHERE o.tenant_id=$1::uuid AND ` + predicate + ` AND o.deleted_at IS NULL
)
SELECT target.tenant_id::text,e.school_id::text,''::text,COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),e.id::text,COALESCE(target.student_id::text,''),COALESCE(target.submission_id::text,''),''::text
FROM target JOIN exam e ON e.tenant_id=target.tenant_id AND e.id=target.exam_id AND e.deleted_at IS NULL
LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL
GROUP BY target.id,target.tenant_id,target.student_id,target.submission_id,e.id`
}

func submissionBoundaryQuery(predicate string) string {
	return `SELECT s.tenant_id::text,e.school_id::text,''::text,COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),s.exam_id::text,COALESCE(s.student_id::text,''),s.id::text,''::text FROM submission s JOIN exam e ON e.tenant_id=s.tenant_id AND e.id=s.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE s.tenant_id=$1::uuid AND ` + predicate + ` AND s.deleted_at IS NULL GROUP BY s.id,e.id`
}

func capturePageBoundaryQuery(predicate string) string {
	return `SELECT cp.tenant_id::text,e.school_id::text,''::text,COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),e.id::text,COALESCE(s.student_id::text,''),COALESCE(s.id::text,''),''::text FROM capture_page cp JOIN capture_batch b ON b.tenant_id=cp.tenant_id AND b.id=cp.capture_batch_id JOIN exam e ON e.tenant_id=b.tenant_id AND e.id=b.exam_id LEFT JOIN submission s ON s.tenant_id=cp.tenant_id AND s.id=cp.submission_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE cp.tenant_id=$1::uuid AND ` + predicate + ` AND cp.deleted_at IS NULL GROUP BY cp.id,e.id,s.id`
}

func taskBoundaryQuery(table string, extraFields string) string {
	return `SELECT t.tenant_id::text,e.school_id::text,''::text,COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),t.exam_id::text,COALESCE(s.student_id::text,''),t.submission_id::text,COALESCE(t.assigned_to::text,'')` + extraFields + ` FROM ` + table + ` t JOIN exam e ON e.tenant_id=t.tenant_id AND e.id=t.exam_id LEFT JOIN submission s ON s.tenant_id=t.tenant_id AND s.id=t.submission_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE t.tenant_id=$1::uuid AND t.id=$2::uuid AND t.deleted_at IS NULL GROUP BY t.id,e.id,s.id`
}

func examOwnedBoundaryQuery(table string) string {
	return `SELECT t.tenant_id::text,e.school_id::text,''::text,COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),t.exam_id::text,''::text,''::text,''::text FROM ` + table + ` t JOIN exam e ON e.tenant_id=t.tenant_id AND e.id=t.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE t.tenant_id=$1::uuid AND t.id=$2::uuid AND t.deleted_at IS NULL GROUP BY t.id,e.id`
}

func examOwnedBoundaryQueryWithoutSoftDelete(table string) string {
	return `SELECT t.tenant_id::text,e.school_id::text,''::text,COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER(WHERE ec.class_id IS NOT NULL),'{}'),t.exam_id::text,''::text,''::text,''::text FROM ` + table + ` t JOIN exam e ON e.tenant_id=t.tenant_id AND e.id=t.exam_id LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL WHERE t.tenant_id=$1::uuid AND t.id=$2::uuid GROUP BY t.id,e.id`
}

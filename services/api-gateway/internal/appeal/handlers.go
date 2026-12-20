package appeal

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/opiniondraft"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
	"edugrade-enterprise/services/api-gateway/internal/workflowactors"
)

const (
	appealManagePermission = "appeal:manage"
	appealWorkPermission   = "appeal:work"
	studentScopeRequired   = "student scope is required"
)

type Handler struct {
	store         Store
	audit         auth.AuditRecorder
	privateDrafts opiniondraft.Store
}

// NewHandler 创建旧版成绩申诉处理器。注册私稿路由时需要通过 WithPrivateDrafts 提供存储。
func NewHandler(store Store, audit auth.AuditRecorder) *Handler {
	return &Handler{store: store, audit: audit}
}

func (h *Handler) CreateAppeal(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input CreateAppealInput
	if !decodeJSON(w, r, &input) {
		return
	}
	if !hasPermission(user, appealManagePermission) {
		studentID, ok := scopedStudentID(user)
		if !ok {
			httpx.Error(w, r, http.StatusForbidden, "student_scope_required", studentScopeRequired)
			return
		}
		if input.StudentID == "" {
			input.StudentID = studentID
		}
		if input.StudentID != studentID {
			httpx.Error(w, r, http.StatusForbidden, "appeal_student_scope_violation", "student can only appeal own grade")
			return
		}
	}
	item, err := h.store.CreateAppeal(r.Context(), user.TenantID, user.ID, input)
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	h.auditAction(r, "appeal.created", "appeal", item.ID, "create appeal")
	httpx.JSON(w, http.StatusCreated, map[string]any{"appeal": item})
}

func (h *Handler) ListAppeals(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	scope, ok := collectionAccessScope(w, r)
	if !ok {
		return
	}
	limit, err := pagination.Limit(r.URL.Query().Get("limit"), 50, 200)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "limit must be between 1 and 200")
		return
	}
	cursor, err := pagination.Decode(r.URL.Query().Get("cursor"))
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	filter := ListFilter{
		AccessScope:     &scope,
		ExamID:          r.URL.Query().Get("exam_id"),
		StudentID:       r.URL.Query().Get("student_id"),
		Status:          r.URL.Query().Get("status"),
		Limit:           limit + 1,
		CursorCreatedAt: cursor.CreatedAt,
		CursorID:        cursor.ID,
	}
	// 查询参数不能扩展访问范围：工作人员限本人受派，学生限本人绑定的学生记录。
	if hasPermission(user, appealWorkPermission) && !hasPermission(user, appealManagePermission) {
		filter.StudentID = ""
		filter.AssignedTo = user.ID
	} else if !hasPermission(user, appealManagePermission) {
		studentID, ok := scopedStudentID(user)
		if !ok {
			httpx.Error(w, r, http.StatusForbidden, "student_scope_required", studentScopeRequired)
			return
		}
		filter.StudentID = studentID
	}
	items, err := h.store.ListAppeals(r.Context(), user.TenantID, filter)
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	if hasPermission(user, appealWorkPermission) && !hasPermission(user, appealManagePermission) {
		for index := range items {
			items[index] = teacherAppealView(items[index])
		}
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	nextCursor := ""
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		nextCursor = pagination.Encode(last.CreatedAt, last.ID)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"appeals": items, "next_cursor": nextCursor, "has_more": hasMore})
}

func (h *Handler) GetAppeal(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	scopedID := ""
	if !hasPermission(user, appealManagePermission) && !hasPermission(user, appealWorkPermission) {
		studentID, ok := scopedStudentID(user)
		if !ok {
			httpx.Error(w, r, http.StatusForbidden, "student_scope_required", studentScopeRequired)
			return
		}
		scopedID = studentID
	}
	item, err := h.store.GetAppeal(r.Context(), user.TenantID, r.PathValue("id"))
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	if hasPermission(user, appealWorkPermission) && !hasPermission(user, appealManagePermission) {
		if item.AssignedTo != user.ID {
			httpx.Error(w, r, http.StatusForbidden, "appeal_assignment_scope_violation", "teacher can only view assigned appeals")
			return
		}
		item = teacherAppealView(item)
	} else if !hasPermission(user, appealManagePermission) {
		if item.StudentID != scopedID {
			httpx.Error(w, r, http.StatusForbidden, "appeal_student_scope_violation", "student can only view own appeal")
			return
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"appeal": item})
}

func (h *Handler) AssignAppeal(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input AssignAppealInput
	if !decodeJSON(w, r, &input) {
		return
	}
	item, err := h.store.AssignAppeal(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	h.auditAction(r, "appeal.assigned", "appeal", item.ID, "assigned_to="+input.AssignedTo)
	httpx.JSON(w, http.StatusOK, map[string]any{"appeal": item})
}

func (h *Handler) SubmitRecommendation(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input SubmitRecommendationInput
	if !decodeJSON(w, r, &input) {
		return
	}
	item, err := h.store.SubmitRecommendation(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	auditReason := fmt.Sprintf("recommendation=%s reason=%s", input.Recommendation, input.Reason)
	if input.RecommendedScore != nil {
		auditReason = fmt.Sprintf("recommendation=%s score=%.2f reason=%s", input.Recommendation, *input.RecommendedScore, input.Reason)
	}
	commitPrivateDraft(r, h.privateDrafts, "legacy-appeal", input.ExpectedRevision)
	h.auditAction(r, "appeal.teacher_recommendation_submitted", "appeal", item.ID, auditReason)
	httpx.JSON(w, http.StatusOK, map[string]any{"appeal": teacherAppealView(item)})
}

// AuthorizeRecommendationReplay 按本次请求的申诉分派检查成功回执。
// 通用门禁也允许校级管理员进入，建议回执只向当前受派人返回。
func (h *Handler) AuthorizeRecommendationReplay(w http.ResponseWriter, r *http.Request, status int) bool {
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return true
	}
	user := mustUser(r)
	boundary, ok := auth.AuthorizedResourceBoundaryFromContext(r.Context(), user, "appeal", strings.TrimSpace(r.PathValue("id")))
	if ok && boundary.AssignedTo == user.ID {
		return true
	}
	writeStoreError(w, r, ErrForbidden)
	return false
}

func teacherAppealView(item Appeal) Appeal {
	item.StudentID = ""
	item.CreatedBy = ""
	item.ReviewedBy = ""
	item.ClosedBy = ""
	if item.Evidence != nil {
		for _, grade := range item.Evidence.HumanGrades {
			delete(grade, "reviewer_id")
		}
	}
	for index := range item.Adjustments {
		item.Adjustments[index].AdjustedBy = ""
	}
	return item
}

func (h *Handler) ReviewAppeal(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input ReviewAppealInput
	if !decodeJSON(w, r, &input) {
		return
	}
	item, adjustment, err := h.store.ReviewAppeal(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	commitPrivateDraft(r, h.privateDrafts, "legacy-appeal", input.ExpectedRevision)
	h.auditAction(r, "appeal.reviewed", "appeal", item.ID, "review appeal")
	if adjustment != nil {
		h.auditAction(r, "appeal.score_adjusted", "score_adjustment", adjustment.ID, "adjust score through appeal")
	}
	response := map[string]any{"appeal": item}
	if adjustment != nil {
		response["score_adjustment"] = adjustment
	}
	httpx.JSON(w, http.StatusOK, response)
}

func (h *Handler) CloseAppeal(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input CloseAppealInput
	if !decodeJSON(w, r, &input) {
		return
	}
	item, err := h.store.CloseAppeal(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	commitPrivateDraft(r, h.privateDrafts, "legacy-appeal", input.ExpectedRevision)
	h.auditAction(r, "appeal.closed", "appeal", item.ID, "close appeal")
	httpx.JSON(w, http.StatusOK, map[string]any{"appeal": item})
}

func (h *Handler) Statistics(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	scope, ok := collectionAccessScope(w, r)
	if !ok {
		return
	}
	stats, err := h.store.Statistics(r.Context(), user.TenantID, StatisticsFilter{AccessScope: &scope, ExamID: r.URL.Query().Get("exam_id")})
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"statistics": stats})
}

func collectionAccessScope(w http.ResponseWriter, r *http.Request) (auth.AccessScope, bool) {
	// appeal:manage 决定能否管理申诉，不会把学校管理员提升为租户范围。
	// 集合没有对象 ID，必须把当前服务端边界传入存储，在分页和统计前筛选。
	scope, ok := auth.AccessScopeFromContext(r.Context())
	if !ok || scope.TenantID != mustUser(r).TenantID {
		httpx.Error(w, r, http.StatusForbidden, "access_scope_required", "access scope is required")
		return auth.AccessScope{}, false
	}
	return scope, true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	if r.Body == nil {
		return true
	}
	if err := json.NewDecoder(r.Body).Decode(target); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_request", "invalid json body")
		return false
	}
	return true
}

func writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, pagination.ErrInvalidCursor):
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "cursor is invalid")
	case errors.Is(err, workflowactors.ErrAssigneeIneligible):
		httpx.Error(w, r, http.StatusForbidden, "appeal_assignee_ineligible", "select an active appeal teacher of this exam subject and school")
	case errors.Is(err, ErrNotFound):
		httpx.Error(w, r, http.StatusNotFound, "appeal_resource_not_found", "appeal resource not found")
	case errors.Is(err, ErrInvalidInput):
		httpx.Error(w, r, http.StatusBadRequest, "invalid_appeal_input", "appeal input is invalid")
	case errors.Is(err, ErrForbidden):
		httpx.Error(w, r, http.StatusForbidden, "appeal_action_forbidden", "appeal action is forbidden")
	case errors.Is(err, ErrInvalidTransition):
		httpx.Error(w, r, http.StatusConflict, "invalid_appeal_transition", "appeal transition is invalid")
	case errors.Is(err, ErrUnpublishedGrade):
		httpx.Error(w, r, http.StatusConflict, "grade_not_published", "grade is not published")
	case errors.Is(err, ErrVersionedAppealRequired):
		httpx.Error(w, r, http.StatusConflict, "versioned_appeal_required", "该考试已发布正式成绩，请使用正式成绩的单题申诉及复评流程。")
	case errors.Is(err, ErrRevisionConflict):
		httpx.Error(w, r, http.StatusConflict, "resource_version_conflict", "appeal was updated by another user; refresh and retry")
	default:
		httpx.Error(w, r, http.StatusInternalServerError, "appeal_operation_failed", "appeal operation failed")
	}
}

func mustUser(r *http.Request) auth.User {
	user, _ := auth.UserFromContext(r.Context())
	return user
}

func hasPermission(user auth.User, permission string) bool {
	for _, item := range user.Permissions {
		if item == permission {
			return true
		}
	}
	return false
}

func scopedStudentID(user auth.User) (string, bool) {
	return auth.ScopedStudentID(user)
}

func (h *Handler) auditAction(r *http.Request, action string, targetType string, targetID string, reason string) {
	user := mustUser(r)
	auth.RecordAudit(r.Context(), h.audit, auth.AuditEvent{
		TenantID:   user.TenantID,
		ActorID:    user.ID,
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		Reason:     reason,
		IPAddress:  httpx.ClientIP(r),
		UserAgent:  r.UserAgent(),
		RequestID:  logger.RequestID(r.Context()),
	})
}

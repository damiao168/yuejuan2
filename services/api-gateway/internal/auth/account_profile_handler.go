package auth

import (
	"context"
	"errors"
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/logger"
)

type accountProfileReader interface {
	ReadAccountProfile(context.Context, string, string) (AccountProfile, error)
}

type accountProfileWriter interface {
	UpdateAccountProfile(context.Context, User, string, UpdateAccountProfileInput) (AccountProfile, bool, error)
}

// UpdateAccountProfileInput 只含本人可维护的资料，省略手机号保留当前绑定。
// 姓名、工号及掩码旧值来自最近一次读取，用于发现并发修改。
type UpdateAccountProfileInput struct {
	DisplayName         string
	EmployeeNo          string
	Phone               *string
	ExpectedDisplayName string
	ExpectedEmployeeNo  string
	ExpectedPhoneMasked string
}

// AccountProfile 是本人可见的资料，不含完整手机号或认证凭据。
type AccountProfile struct {
	ID               string   `json:"id"`
	Username         string   `json:"username"`
	DisplayName      string   `json:"display_name"`
	PhoneMasked      string   `json:"phone_masked"`
	EmployeeNo       string   `json:"employee_no"`
	SchoolID         string   `json:"school_id"`
	TeachingSubjects []string `json:"teaching_subjects"`
	Roles            []string `json:"roles"`
}

// AccountProfile 只读取已认证账号本人；资料中的任教学科不能在此变成自行授权的写入口。
func (h *Handler) AccountProfile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := UserFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}
	repository, ok := h.store.(accountProfileReader)
	if !ok {
		httpx.Error(w, r, http.StatusServiceUnavailable, "account_profile_unavailable", "account profile is temporarily unavailable")
		return
	}
	profile, err := repository.ReadAccountProfile(r.Context(), actor.TenantID, actor.ID)
	if err != nil {
		if errors.Is(err, ErrInvalidCredentials) {
			httpx.Error(w, r, http.StatusUnauthorized, "unauthenticated", "authentication required")
		} else {
			httpx.Error(w, r, http.StatusServiceUnavailable, "account_profile_unavailable", "account profile is temporarily unavailable")
		}
		return
	}
	// 明确投影字段，不能直接序列化含密码哈希、完整手机号和安全版本的仓储对象。
	if profile.TeachingSubjects == nil {
		profile.TeachingSubjects = []string{}
	}
	profile.Roles = actor.Roles
	httpx.JSON(w, http.StatusOK, map[string]any{"profile": profile})
}

// UpdateAccountProfile 只允许会话本人修改姓名、工号与手机号。
// 登录别名实变时仓储已撤销所有会话，通知客户端清除本地登录状态。
func (h *Handler) UpdateAccountProfile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := UserFromContext(r.Context())
	token := sessionToken(r, h.cookieName)
	if !ok || token == "" {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthenticated", authRequiredMessage)
		return
	}
	if IsServiceUser(actor) {
		writeManagedProfileError(w, r, ErrUserStatusForbidden)
		return
	}
	repository, ok := h.store.(accountProfileWriter)
	if !ok {
		httpx.Error(w, r, http.StatusServiceUnavailable, "account_profile_unavailable", "account profile is temporarily unavailable")
		return
	}
	input, err := decodeAccountProfileUpdate(w, r)
	if err != nil {
		if authRequestBodyTooLarge(err) {
			httpx.Error(w, r, http.StatusRequestEntityTooLarge, "request_body_too_large", "request body is too large")
			return
		}
		httpx.Error(w, r, http.StatusBadRequest, "invalid_request", "invalid profile fields")
		return
	}
	profile, changed, err := repository.UpdateAccountProfile(r.Context(), actor, HashToken(token), input)
	if errors.Is(err, ErrUnauthenticated) {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthenticated", authRequiredMessage)
		return
	}
	if err != nil {
		writeManagedProfileError(w, r, err)
		return
	}
	// 旧掩码已在账户锁内核对。审计不能直接保存含完整手机号的请求。
	RecordAudit(r.Context(), h.store, AuditEvent{
		TenantID: actor.TenantID, ActorID: actor.ID, Action: "auth.user_profile_updated", TargetType: "user", TargetID: actor.ID,
		BeforeValue: map[string]any{"display_name": input.ExpectedDisplayName, "employee_no": input.ExpectedEmployeeNo, "phone_masked": input.ExpectedPhoneMasked},
		AfterValue:  map[string]any{"display_name": profile.DisplayName, "employee_no": profile.EmployeeNo, "phone_masked": profile.PhoneMasked, "login_identity_changed": changed},
		Reason:      "update own account profile", IPAddress: h.remoteIP(r), UserAgent: r.UserAgent(), RequestID: logger.RequestID(r.Context()),
	})
	if changed {
		http.SetCookie(w, h.clearSessionCookie())
		http.SetCookie(w, h.clearDeviceCookie())
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"profile": profile, "login_identity_changed": changed})
}

func decodeAccountProfileUpdate(w http.ResponseWriter, r *http.Request) (UpdateAccountProfileInput, error) {
	// 用精确字段名区分省略、空串和 null。工号可清空，三个旧值即使为空也必须提交。
	var fields map[string]*string
	if err := decodeAuthJSON(w, r, &fields, true); err != nil {
		return UpdateAccountProfileInput{}, err
	}
	phone, supplied := fields["phone"]
	delete(fields, "phone")
	if (supplied && phone == nil) || len(fields) != 5 || fields["display_name"] == nil || fields["employee_no"] == nil ||
		fields["expected_display_name"] == nil || fields["expected_employee_no"] == nil || fields["expected_phone_masked"] == nil {
		return UpdateAccountProfileInput{}, errInvalidManagedProfile
	}
	return UpdateAccountProfileInput{
		DisplayName: *fields["display_name"], EmployeeNo: *fields["employee_no"], Phone: phone,
		ExpectedDisplayName: *fields["expected_display_name"], ExpectedEmployeeNo: *fields["expected_employee_no"], ExpectedPhoneMasked: *fields["expected_phone_masked"],
	}, nil
}

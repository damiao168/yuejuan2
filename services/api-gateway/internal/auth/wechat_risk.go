package auth

import (
	"net/http"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/logger"
)

func (h *Handler) evaluateWechatLoginRisk(r *http.Request, user User, challenge WechatLoginChallenge, sessionType string, now time.Time) (LoginRiskEvaluation, LoginRiskContextRequest) {
	request := LoginRiskContextRequest{
		TenantID: user.TenantID, UserID: user.ID, UserAgentHash: hashUserAgent(r.UserAgent()),
		IPPrefix: networkPrefix(h.remoteIP(r)), Now: now,
	}
	if !challenge.PublicDevice {
		if deviceToken := h.deviceToken(r); deviceToken != "" {
			request.DeviceTokenHash = HashToken(deviceToken)
		}
	}
	// 微信会话复用密码登录的同一评估器及策略；风险存储故障仍按现有规则中性降级并留下审计。
	evaluation, err := h.loginService.risk.EvaluateLogin(WithUser(r.Context(), user), request, sessionType)
	if err != nil {
		RecordAudit(r.Context(), h.store, AuditEvent{
			TenantID: user.TenantID, ActorID: user.ID, Action: "auth.risk_evaluation_degraded",
			TargetType: "user", TargetID: user.ID, Reason: "risk context unavailable; neutral decision used",
			AfterValue: map[string]any{
				"auth_method": "wechat", "risk_level": evaluation.Decision.Level,
				"risk_action": evaluation.Decision.Action, "risk_policy_version": evaluation.Decision.PolicyVersion,
			},
			IPAddress: h.remoteIP(r), UserAgent: r.UserAgent(), RequestID: logger.RequestID(r.Context()),
		})
	}
	return evaluation, request
}

func (h *Handler) persistWechatLoginRisk(r *http.Request, user User, challenge WechatLoginChallenge, evaluation LoginRiskEvaluation, request LoginRiskContextRequest, sessionID string, result *LoginResult) {
	if !evaluation.Persistent {
		return
	}
	ctx := WithUser(r.Context(), user)
	// 会话创建已经成功；画像和设备记录失败只写降级审计，不能回退已消费的挑战或重发会话。
	if err := h.loginService.risk.RecordLogin(ctx, RiskEvent{
		TenantID: user.TenantID, UserID: user.ID, SessionID: sessionID,
		Purpose: evaluation.Decision.Purpose, Level: evaluation.Decision.Level, Action: evaluation.Decision.Action,
		Score: evaluation.Decision.Score, ReasonCodes: evaluation.Decision.ReasonCodes,
		FamilyScores: evaluation.Decision.FamilyScores, EvidenceQuality: evaluation.Decision.EvidenceQuality,
		PolicyVersion: evaluation.Decision.PolicyVersion, UserAgentHash: request.UserAgentHash, IPPrefix: request.IPPrefix,
		DeviceRecognized: evaluation.Context.KnownDevice, DeviceTrusted: evaluation.Context.TrustedDevice, OccurredAt: request.Now,
	}); err != nil {
		h.auditWechatRiskPersistenceFailure(r, user, "auth.risk_event_persist_failed")
	}
	if challenge.PublicDevice {
		return
	}
	deviceToken, deviceTokenHash := h.deviceToken(r), request.DeviceTokenHash
	newDeviceToken := false
	if !evaluation.Context.KnownDevice {
		var err error
		deviceToken, deviceTokenHash, err = NewToken()
		newDeviceToken = err == nil
	}
	if deviceTokenHash == "" {
		return
	}
	expiresAt := request.Now.Add(h.loginService.options.DeviceBindingTTL)
	if err := h.loginService.risk.ObserveDevice(ctx, ObservedDeviceInput{
		TenantID: user.TenantID, UserID: user.ID, TokenHash: deviceTokenHash,
		UserAgentHash: request.UserAgentHash, IPPrefix: request.IPPrefix,
		AssuranceLevel: 1, TrustBasis: "wechat_observed", Now: request.Now, ExpiresAt: expiresAt,
	}); err != nil {
		h.auditWechatRiskPersistenceFailure(r, user, "auth.device_binding_persist_failed")
	} else if newDeviceToken {
		// 只在绑定已保存后返回 Cookie；扫码设备观察仍为等级 1，不能宣称已完成更高等级认证。
		result.DeviceToken, result.DeviceTokenExpiresAt = deviceToken, expiresAt
	}
}

func (h *Handler) auditWechatRiskPersistenceFailure(r *http.Request, user User, action string) {
	RecordAudit(r.Context(), h.store, AuditEvent{
		TenantID: user.TenantID, ActorID: user.ID, Action: action, TargetType: "user", TargetID: user.ID,
		Reason: "wechat login risk persistence failed", IPAddress: h.remoteIP(r),
		UserAgent: r.UserAgent(), RequestID: logger.RequestID(r.Context()),
	})
}

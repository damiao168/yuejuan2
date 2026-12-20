package schoolassistant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"edugrade-enterprise/services/api-gateway/internal/modelprovider"
)

func (h *Handler) ConversationStream(w http.ResponseWriter, r *http.Request) {
	var input ConversationRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, modelgovernance.ChatRequestBodyLimit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		httpx.Error(w, r, 400, "invalid_json", "请求必须为包含已知字段的 JSON 对象。")
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		httpx.Error(w, r, 400, "invalid_json", "请求只能包含一个 JSON 对象。")
		return
	}
	user, _, err := principal(r.Context())
	if err != nil {
		writeQueryError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), conversationTimeout)
	defer cancel()
	// 共享额度无法确认时返回助手不可用，避免每个网关单独放行五个请求。
	release, allowed, err := h.conversation.deps.Limiter.Acquire(ctx, user.TenantID, user.ID)
	if err != nil {
		writeQueryError(w, r, err)
		return
	}
	if !allowed {
		httpx.Error(w, r, http.StatusTooManyRequests, "ai_chat_concurrency_limit", "最多同时进行 5 个对话。")
		return
	}
	defer release()
	if ctx.Err() != nil {
		return
	}
	// 页面范围、消息角色和模型配置在流开始前核实；模型提出的新资源在工具执行时再次授权。
	p, err := h.conversation.prepare(ctx, input)
	if err != nil {
		writeQueryError(w, r, err)
		return
	}
	var stream *httpx.SSEWriter
	var stopCancel func() bool
	var streamStartFailed bool
	var pending []ConversationEvent
	seq := 0
	writeEvent := func(event ConversationEvent) error {
		seq = event.Seq
		return stream.WriteJSON(event.Type, event, event.Type == "done")
	}
	startStream := func() error {
		if stream != nil {
			return nil
		}
		var err error
		stream, err = httpx.StartSSE(r.Context(), w, "no-store, no-transform", h.conversation.deps.ReportPanic)
		if err != nil {
			streamStartFailed = true
			return err
		}
		// 运行模型的截止时间独立于传输，超时时仍可以发送最后一条错误事件。
		stopCancel = context.AfterFunc(stream.Context(), cancel)
		for _, event := range pending {
			if err := writeEvent(event); err != nil {
				return err
			}
		}
		pending = nil
		return nil
	}
	defer func() {
		if stream != nil {
			stopCancel()
			stream.Close()
		}
	}()
	if h.conversation.deps.RequestsPerMinute > 0 {
		// 模型信息和本地预算会在首个模型派发前生成。先暂存帧，配额拒绝仍可返回 HTTP 状态。
		p.startStream = startStream
	} else if err := startStream(); err != nil {
		return
	}
	emit := func(event ConversationEvent) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if stream == nil {
			pending = append(pending, event)
			return nil
		}
		return writeEvent(event)
	}
	err = h.conversation.run(ctx, p, emit)
	if streamStartFailed || r.Context().Err() != nil {
		return
	}
	if stream == nil {
		code, _ := conversationError(err)
		if code == conversationQuotaExceeded || code == conversationQuotaUnavailable {
			writeQueryError(w, r, err)
			return
		}
		// 本地预算失败或熔断早于派发时，仍回传原有 SSE 错误与先前的诊断帧。
		if err := startStream(); err != nil {
			return
		}
	}
	if err != nil && stream.Context().Err() == nil {
		code, message := conversationError(err)
		writeAssistantStreamError(stream, ConversationEvent{Type: "error", RequestID: p.requestID, Seq: seq + 1, Code: code, Message: message}, p.requestID)
	}
}

func conversationError(err error) (string, string) {
	var rejection *queryError
	if errors.As(err, &rejection) {
		return rejection.code, rejection.message
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "ai_chat_timeout", "对话处理超时，请缩小问题范围后重试。"
	}
	if errors.Is(err, modelprovider.ErrCircuitOpen) {
		return modelprovider.CircuitOpenCode, modelprovider.CircuitOpenMessage
	}
	if errors.Is(err, modelgovernance.ErrAgentImagesUnsupported) {
		return "ai_chat_images_unsupported", "当前学校模型不支持图片，请联系管理员更换支持图片的对话模型，或开启新对话发送文字。"
	}
	if errors.Is(err, modelgovernance.ErrAgentContextExceeded) {
		return "ai_chat_context_exceeded", "本次问题或附件超过当前模型的上下文预算，请缩小内容或开启新对话。"
	}
	if errors.Is(err, modelgovernance.ErrAgentTurnBudgetExceeded) {
		return "ai_chat_budget_exceeded", "本次提问的累计额度不足，请缩小查询范围或减少分析步骤。"
	}
	if errors.Is(err, modelgovernance.ErrAgentContextPolicy) {
		return "ai_chat_context_unavailable", "当前模型的上下文容量配置无效，请联系管理员核对。"
	}
	if errors.Is(err, errConversationBudget) {
		return "ai_chat_budget_exceeded", "本次提问的用量或查询步骤已达到预算，请缩小范围或减少分析步骤。"
	}
	if errors.Is(err, modelgovernance.ErrAgentResponseTruncated) {
		return "ai_chat_answer_truncated", "本次模型输出未完成，请缩小问题范围或调整模型输出上限后重试。"
	}
	if errors.Is(err, modelgovernance.ErrAgentToolsUnsupported) {
		return "ai_chat_tools_unsupported", "当前模型不支持业务工具调用，请联系平台管理员更换兼容模型。"
	}
	var providerErr modelgovernance.ManagedChatProviderError
	if errors.As(err, &providerErr) && providerErr.StatusCode == 429 {
		return "ai_chat_rate_limited", "模型服务繁忙，请稍后重试。"
	}
	return "ai_chat_provider_failed", "模型暂时无法回答，请稍后重试。"
}

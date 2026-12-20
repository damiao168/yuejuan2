package modelgovernance

import (
	"context"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/modelprovider"
	"errors"
	"github.com/google/uuid"
	"log/slog"
	"net/http"
)

func (h *Handler) GetManagedChatModel(w http.ResponseWriter, r *http.Request) {
	h.getChatModels(w, r)
}

func (h *Handler) CreateManagedChatCompletion(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), managedChatRequestTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	release := h.reserveManagedChat(w, r, ctx)
	if release == nil {
		return
	}
	defer release()
	store, ok := h.managedAPIStore(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, managedChatBodyLimit)
	var input ManagedChatRequest
	if !decodeStrictJSON(w, r, &input) {
		return
	}
	messages, err := normalizeManagedChatMessages(input.Messages)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_ai_chat_request", "对话内容为空、过长或格式不正确")
		return
	}
	connection, err := ResolveChatManagedAPI(r.Context(), store, mustUser(r).TenantID, input.ModelConfigID)
	if err != nil || connection == nil {
		if writeManagedChatContextError(w, r, err) {
			return
		}
		httpx.Error(w, r, http.StatusServiceUnavailable, "ai_chat_model_unavailable", "当前没有可用的学校对话模型，请联系平台管理员")
		return
	}
	messages, ok = prepareManagedChatForHandler(w, r, connection.Config, messages)
	if !ok {
		return
	}
	chatter := h.managedAPIChatter
	if chatter == nil {
		chatter = NewHTTPManagedAPIChatter(0)
	}
	// 每次实际生成都有服务端唯一计量ID；客户端追踪ID只作关联，不承担幂等身份。
	generationID := uuid.NewString()
	var completion ManagedChatCompletion
	dispatchCtx, err := h.managedChatQuota.dispatchContext(r.Context(), mustUser(r).TenantID, chatter, nil)
	if err == nil {
		completion, err = chatter.Chat(dispatchCtx, *connection, messages)
	}
	if err != nil {
		if writeManagedChatQuotaError(w, r, err) {
			return
		}
		if errors.Is(err, modelprovider.ErrCircuitOpen) {
			httpx.Error(w, r, http.StatusServiceUnavailable, modelprovider.CircuitOpenCode, modelprovider.CircuitOpenMessage)
			return
		}
		if !errors.Is(err, errManagedChatDispatchAborted) {
			h.recordUsage(r.Context(), ModelUsageEvent{TenantID: mustUser(r).TenantID, RequestID: generationID, Feature: "school_ai_chat", ProviderKey: connection.Config.ProviderKey, ModelName: connection.Config.ModelName, Status: "failed", Metadata: map[string]any{"trace_request_id": logger.RequestID(r.Context()), "message_count": len(messages)}})
		}
		if writeManagedChatContextError(w, r, err) {
			return
		}
		var providerErr ManagedChatProviderError
		if errors.As(err, &providerErr) && providerErr.StatusCode == http.StatusTooManyRequests {
			httpx.Error(w, r, http.StatusTooManyRequests, "ai_chat_rate_limited", "模型服务繁忙，请稍后重试")
			return
		}
		httpx.Error(w, r, http.StatusBadGateway, "ai_chat_provider_failed", "模型暂时无法回答，请稍后重试")
		return
	}
	h.recordUsage(r.Context(), ModelUsageEvent{TenantID: mustUser(r).TenantID, RequestID: generationID, Feature: "school_ai_chat", ProviderKey: connection.Config.ProviderKey, ModelName: connection.Config.ModelName, InputTokens: completion.Usage.InputTokens, OutputTokens: completion.Usage.OutputTokens, CachedInputTokens: completion.Usage.CachedInputTokens, ReasoningTokens: completion.Usage.ReasoningTokens, TotalTokens: completion.Usage.TotalTokens, Status: "succeeded", Metadata: map[string]any{"trace_request_id": logger.RequestID(r.Context()), "message_count": len(messages), "finish_reason": completion.FinishReason}})
	h.auditAction(r, "model.managed_chat_completed", "managed_model_api_config", connection.Config.ID, "school administrator used the managed model chat",
		map[string]any{"provider_key": connection.Config.ProviderKey, "model_name": connection.Config.ModelName, "message_count": len(messages), "total_tokens": completion.Usage.TotalTokens, "finish_reason": completion.FinishReason})
	httpx.JSON(w, http.StatusOK, map[string]any{"completion": completion})
}

// 同步和流式聊天按认证租户及账号共用额度。Redis 不可用时拒绝请求，避免网关各自放行。
func (h *Handler) reserveManagedChat(w http.ResponseWriter, r *http.Request, ctx context.Context) func() {
	user := mustUser(r)
	release, allowed, err := h.managedChatLimiter.Acquire(ctx, user.TenantID, user.ID)
	if err != nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "ai_chat_limiter_unavailable", "对话暂不可用，请稍后重试")
		return nil
	}
	if !allowed {
		httpx.Error(w, r, http.StatusTooManyRequests, "ai_chat_concurrency_limit", "最多同时进行 5 个对话")
		return nil
	}
	return release
}

func (h *Handler) StreamManagedChatCompletion(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), managedChatRequestTimeout)
	defer cancel()
	release := h.reserveManagedChat(w, r, ctx)
	if release == nil {
		return
	}
	defer release()
	store, ok := h.managedAPIStore(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, managedChatBodyLimit)
	var input ManagedChatRequest
	if !decodeStrictJSON(w, r, &input) {
		return
	}
	messages, err := normalizeManagedChatMessages(input.Messages)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_ai_chat_request", "对话内容为空、过长或格式不正确")
		return
	}
	connection, err := ResolveChatManagedAPI(ctx, store, mustUser(r).TenantID, input.ModelConfigID)
	if err != nil || connection == nil {
		if writeManagedChatContextError(w, r, err) {
			return
		}
		httpx.Error(w, r, http.StatusServiceUnavailable, "ai_chat_model_unavailable", "当前没有可用的学校对话模型，请联系平台管理员")
		return
	}
	// 在提交 SSE 响应头前完成预算检查，超限以可读 HTTP 错误返回，不能先启动模型生成。
	messages, ok = prepareManagedChatForHandler(w, r, connection.Config, messages)
	if !ok {
		return
	}
	chatter := h.managedAPIChatter
	if chatter == nil {
		chatter = NewHTTPManagedAPIChatter(0)
	}
	generationID := uuid.NewString()
	var stream *httpx.SSEWriter
	var stopCancel func() bool
	var streamStartFailed bool
	startStream := func() error {
		var err error
		stream, err = httpx.StartSSE(r.Context(), w, "no-cache, no-transform", h.reportPanic)
		if err != nil {
			streamStartFailed = true
			return err
		}
		// 客户端断开时取消模型。模型达到总时限时保留传输上下文，以便写出结束事件。
		stopCancel = context.AfterFunc(stream.Context(), cancel)
		return nil
	}
	defer func() {
		if stream != nil {
			stopCancel()
			stream.Close()
		}
	}()
	if h.managedChatQuota.limit <= 0 {
		if err := startStream(); err != nil {
			return
		}
	}
	var completionObserved bool
	emit := func(event ManagedChatEvent) error {
		if event.Type == "done" && event.Completion != nil {
			completionObserved = true
			h.recordUsage(r.Context(), ModelUsageEvent{TenantID: mustUser(r).TenantID, RequestID: generationID, Feature: "school_ai_chat", ProviderKey: connection.Config.ProviderKey, ModelName: connection.Config.ModelName, InputTokens: event.Completion.Usage.InputTokens, OutputTokens: event.Completion.Usage.OutputTokens, CachedInputTokens: event.Completion.Usage.CachedInputTokens, ReasoningTokens: event.Completion.Usage.ReasoningTokens, TotalTokens: event.Completion.Usage.TotalTokens, Status: "succeeded", Metadata: map[string]any{"trace_request_id": logger.RequestID(r.Context()), "message_count": len(messages), "finish_reason": event.Completion.FinishReason, "stream": true}})
			h.auditAction(r, "model.managed_chat_completed", "managed_model_api_config", connection.Config.ID, "school administrator used the managed model chat",
				map[string]any{"provider_key": connection.Config.ProviderKey, "model_name": connection.Config.ModelName, "message_count": len(messages), "total_tokens": event.Completion.Usage.TotalTokens, "finish_reason": event.Completion.FinishReason})
		}
		return stream.WriteJSON("", event, event.Type == "done" || event.Type == "error")
	}
	dispatchCtx, err := h.managedChatQuota.dispatchContext(ctx, mustUser(r).TenantID, chatter, startStream)
	if err == nil {
		if streamer, ok := chatter.(ManagedAPIStreamChatter); ok {
			err = streamer.StreamChat(dispatchCtx, *connection, messages, emit)
		} else {
			var completion ManagedChatCompletion
			completion, err = chatter.Chat(dispatchCtx, *connection, messages)
			if err == nil {
				err = emit(ManagedChatEvent{Type: "done", Completion: &completion})
			}
		}
	}
	if err != nil && !streamStartFailed && r.Context().Err() == nil {
		if stream == nil {
			if writeManagedChatQuotaError(w, r, err) {
				return
			}
			// 熔断和上游准备错误保留原有 SSE 终止事件，只有配额错误在首帧前用 HTTP 表达。
			if err := startStream(); err != nil {
				return
			}
		}
		if errors.Is(err, modelprovider.ErrCircuitOpen) {
			_ = emit(ManagedChatEvent{Type: "error", Code: modelprovider.CircuitOpenCode, Message: modelprovider.CircuitOpenMessage})
			return
		}
		// 向客户端推送完成事件失败时，供应商用量已经返回，继续保留成功事件的状态。
		if !completionObserved && !errors.Is(err, errManagedChatDispatchAborted) {
			h.recordUsage(r.Context(), ModelUsageEvent{TenantID: mustUser(r).TenantID, RequestID: generationID, Feature: "school_ai_chat", ProviderKey: connection.Config.ProviderKey, ModelName: connection.Config.ModelName, Status: "failed", Metadata: map[string]any{"trace_request_id": logger.RequestID(r.Context()), "message_count": len(messages), "stream": true}})
		}
		_ = emit(ManagedChatEvent{Type: "error"})
	}
}

func prepareManagedChatForHandler(w http.ResponseWriter, r *http.Request, config ManagedAPIConfig, messages []ManagedChatMessage) ([]ManagedChatMessage, bool) {
	prepared, usage, err := prepareManagedChatContext(config, messages)
	if err != nil {
		if !writeManagedChatContextError(w, r, err) {
			httpx.Error(w, r, http.StatusBadRequest, "invalid_ai_chat_request", "对话内容为空、过长或格式不正确")
		}
		return nil, false
	}
	slog.InfoContext(r.Context(), "managed chat context budget", "event", "school_assistant_context_budget", "feature", "school_ai_chat",
		"estimated_input_tokens", usage.EstimatedInputTokens, "input_budget_tokens", usage.InputBudgetTokens,
		"max_output_tokens", usage.MaxOutputTokens, "context_window_tokens", usage.ContextWindowTokens,
		"dropped_messages", usage.DroppedMessages, "estimation_method", usage.EstimationMethod)
	return prepared, true
}

func writeManagedChatContextError(w http.ResponseWriter, r *http.Request, err error) bool {
	if errors.Is(err, ErrAgentContextExceeded) {
		httpx.Error(w, r, http.StatusBadRequest, "ai_chat_context_exceeded", "本次问题或附件超过当前模型的上下文预算，请缩小内容或开启新对话。")
		return true
	}
	if errors.Is(err, ErrAgentContextPolicy) {
		httpx.Error(w, r, http.StatusServiceUnavailable, "ai_chat_context_unavailable", "当前模型的上下文容量配置无效，请联系管理员核对。")
		return true
	}
	return false
}

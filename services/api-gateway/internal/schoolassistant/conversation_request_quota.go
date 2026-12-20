package schoolassistant

import (
	"context"
	"errors"
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
)

const conversationQuotaExceeded = "model_quota_exceeded"
const conversationQuotaUnavailable = "model_quota_unavailable"

type conversationBeforeDispatchKey struct{}

type conversationDispatchRejection struct{ error }

func (e *conversationDispatchRejection) Unwrap() error { return e.error }

func isConversationDispatchRejection(err error) bool {
	var rejection *conversationDispatchRejection
	return errors.As(err, &rejection)
}

func conversationDispatchError(err, replacement error) error {
	if isConversationDispatchRejection(err) {
		return &conversationDispatchRejection{replacement}
	}
	return replacement
}

func (s *ConversationService) withConversationModelQuota(ctx context.Context, p preparedConversation) context.Context {
	if s.deps.RequestsPerMinute <= 0 {
		return ctx
	}
	beforeDispatch := func(ctx context.Context) error {
		if err := s.acquireConversationModelQuota(ctx, p.user.TenantID); err != nil {
			return &conversationDispatchRejection{err}
		}
		// 首次准入允许提交 SSE 头，后续准入沿用已经打开的流。
		if p.startStream != nil {
			if err := p.startStream(); err != nil {
				return &conversationDispatchRejection{err}
			}
		}
		if err := ctx.Err(); err != nil {
			return &conversationDispatchRejection{err}
		}
		return nil
	}
	return context.WithValue(ctx, conversationBeforeDispatchKey{}, beforeDispatch)
}

func (s *ConversationService) acquireConversationModelQuota(ctx context.Context, tenantID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.deps.RequestQuota != nil {
		allowed, err := s.deps.RequestQuota.Acquire(ctx, tenantID, s.deps.RequestsPerMinute)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			if allowed {
				return nil
			}
			return reject(http.StatusTooManyRequests, conversationQuotaExceeded, "学校助手的模型请求已达到分钟额度，请稍后重试。")
		}
	}
	// 共享额度无法确认时停止派发，避免各网关分别放行。
	return reject(http.StatusServiceUnavailable, conversationQuotaUnavailable, "暂时无法确认学校助手的模型请求额度，请稍后重试。")
}

func conversationModelDispatchContext(ctx context.Context, model any) (context.Context, error) {
	beforeDispatch, _ := ctx.Value(conversationBeforeDispatchKey{}).(func(context.Context) error)
	if beforeDispatch == nil {
		return ctx, nil
	}
	if _, ok := model.(*modelgovernance.HTTPAgentModel); ok {
		return modelgovernance.WithAgentBeforeDispatch(ctx, beforeDispatch), nil
	}
	// 注入的模型没有受管 HTTP 派发钩子；调用其方法就是可用的准入边界。
	return ctx, beforeDispatch(ctx)
}

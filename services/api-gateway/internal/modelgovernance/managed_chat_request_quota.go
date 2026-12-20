package modelgovernance

import (
	"context"
	"errors"
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/modelprovider"
	"edugrade-enterprise/services/api-gateway/internal/modelquota"
)

var (
	errManagedChatQuotaExceeded    = errors.New("model_quota_exceeded")
	errManagedChatQuotaUnavailable = errors.New("model_quota_unavailable")
	errManagedChatDispatchAborted  = errors.New("managed chat dispatch aborted")
)

type managedChatRequestQuota struct {
	limiter modelquota.RequestLimiter
	limit   int64
}

type managedChatBeforeDispatchKey struct{}

// WithManagedChatRequestQuota 为通用聊天配置租户分钟额度。零值保留既有并发限制和流式行为。
func (h *Handler) WithManagedChatRequestQuota(limiter modelquota.RequestLimiter, limit int64) *Handler {
	h.managedChatQuota = managedChatRequestQuota{limiter: limiter, limit: limit}
	return h
}

func (q managedChatRequestQuota) dispatchContext(ctx context.Context, tenantID string, chatter ManagedAPIChatter, startStream func() error) (context.Context, error) {
	if q.limit <= 0 {
		return ctx, nil
	}
	admit := func(ctx context.Context) error {
		if err := q.acquire(ctx, tenantID); err != nil {
			return err
		}
		// Redis 授权后先开始流，连接写入失败则停止派发。已占额度仍按窗口过期。
		if startStream != nil {
			if err := startStream(); err != nil {
				return errors.Join(errManagedChatDispatchAborted, err)
			}
		}
		if err := ctx.Err(); err != nil {
			return errors.Join(errManagedChatDispatchAborted, err)
		}
		return nil
	}
	if _, ok := chatter.(*HTTPManagedAPIChatter); ok {
		return context.WithValue(ctx, managedChatBeforeDispatchKey{}, admit), nil
	}
	// 注入的聊天实现没有受管 HTTP 钩子，调用其方法前执行相同的准入。
	return ctx, admit(ctx)
}

func (q managedChatRequestQuota) acquire(ctx context.Context, tenantID string) error {
	if err := ctx.Err(); err != nil {
		return errors.Join(errManagedChatDispatchAborted, err)
	}
	if q.limiter == nil {
		return errManagedChatQuotaUnavailable
	}
	allowed, err := q.limiter.Acquire(ctx, tenantID, q.limit)
	if ctx.Err() != nil {
		return errors.Join(errManagedChatDispatchAborted, ctx.Err())
	}
	if err != nil {
		return errManagedChatQuotaUnavailable
	}
	if !allowed {
		return errManagedChatQuotaExceeded
	}
	return nil
}

// 准入只接通用聊天已构建的上游请求。共享熔断先于配额，其他受管生成和探测沿用原入口。
func doManagedChatGeneration(client *http.Client, req *http.Request, config ManagedAPIConfig) (*http.Response, error) {
	if admit, _ := req.Context().Value(managedChatBeforeDispatchKey{}).(func(context.Context) error); admit != nil {
		return modelprovider.GenerationCircuit.DoWithAdmission(client, req, managedProviderKey(config), admit)
	}
	return doManagedGeneration(client, req, config)
}

func writeManagedChatQuotaError(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, errManagedChatQuotaExceeded):
		httpx.Error(w, r, http.StatusTooManyRequests, errManagedChatQuotaExceeded.Error(), "学校的模型请求已达到分钟额度，请稍后重试。")
	case errors.Is(err, errManagedChatQuotaUnavailable):
		httpx.Error(w, r, http.StatusServiceUnavailable, errManagedChatQuotaUnavailable.Error(), "暂时无法确认学校的模型请求额度，请稍后重试。")
	default:
		return false
	}
	return true
}

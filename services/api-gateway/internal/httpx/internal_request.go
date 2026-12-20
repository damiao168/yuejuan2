package httpx

import (
	"context"
	"io"
	"net/http"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/logger"
)

// NewInternalServiceClient 让内部令牌和请求体只发往已配置的服务。TLS 沿用系统信任库。
func NewInternalServiceClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// NewInternalRequest 从网关的请求上下文传递关联编号，不复制账号、业务请求体或幂等键中的标识。
func NewInternalRequest(ctx context.Context, method, endpoint string, body io.Reader) (*http.Request, error) {
	request, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	if id := logger.RequestID(ctx); id != "" {
		request.Header.Set("X-Request-ID", id)
	}
	return request, nil
}

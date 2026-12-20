package observability

import (
	"context"
	"os"

	"edugrade-enterprise/services/api-gateway/internal/logger"
)

type registryContextKey struct{}

var binaryStreamLogger = logger.New(os.Stderr, "error")

// RecordBinaryStreamError 记录响应提交后无法改写 HTTP 状态的传输故障。
// reason 由流式响应处理器传入固定分类，不能包含对象标识、存储地址或原始错误。
func RecordBinaryStreamError(ctx context.Context, resourceType, reason string, written, expected int64) {
	switch resourceType {
	case "answer_segment", "file_asset", "gold_paper", "score_release_anonymous_page", "submission_page":
	default:
		resourceType = "other"
	}
	if registry, _ := ctx.Value(registryContextKey{}).(*Registry); registry != nil {
		registry.binaryStreamErrors.WithLabelValues(resourceType).Inc()
	}
	binaryStreamLogger.Error(ctx, "binary_stream_failed", map[string]any{
		"resource_type":  resourceType,
		"reason":         reason,
		"bytes_written":  written,
		"expected_bytes": expected,
	})
}

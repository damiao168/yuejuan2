package binaryresourcehttp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"syscall"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/binaryresource"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/observability"
)

const transferAuditTimeout = 5 * time.Second

var errSizeMismatch = errors.New("binary resource size mismatch")

type routineAccessLogKey struct{}

// WithRoutineAccessLog 给允许分级的看图入口提供部署配置的日志出口。
func WithRoutineAccessLog(next http.Handler, logg *logger.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), routineAccessLogKey{}, logg)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Serve 在调用方完成自身授权检查后，为直接路由和委托路由写入相同的私有对象响应。
func Serve(w http.ResponseWriter, r *http.Request, resource binaryresource.Resource, audit auth.AuditRecorder) {
	if resource.ETag != "" {
		w.Header().Set("ETag", resource.ETag)
	}
	if resource.CacheControl != "" {
		w.Header().Set("Cache-Control", resource.CacheControl)
	}
	if resource.ETag != "" {
		w.Header().Set("X-Content-Type-Options", "nosniff")
	}
	if resource.ETag != "" && r.Header.Get("If-None-Match") == resource.ETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if resource.ETag != "" && resource.AllowHead && r.Method == http.MethodHead {
		setContentHeaders(w, resource)
		w.WriteHeader(http.StatusOK)
		return
	}
	body, err := resource.Open(r.Context())
	if err != nil {
		httpx.Error(w, r, http.StatusBadGateway, "object_storage_failed", resource.OpenErrorMessage)
		return
	}
	if resource.BeforeBody != nil {
		if err := resource.BeforeBody(r.Context()); err != nil {
			_ = body.Close()
			w.Header().Del("ETag")
			httpx.Error(w, r, http.StatusServiceUnavailable, "binary_resource_audit_unavailable", "无法记录本次下载，请稍后重试。")
			return
		}
	}
	if resource.ETag == "" {
		w.Header().Set("X-Content-Type-Options", "nosniff")
	}
	// 打开失败仍由 JSON 错误响应处理，不能使用对象的长度和文件名。
	setContentHeaders(w, resource)
	// 对象正文的响应头只在成功打开对象后的 GET 返回，避免把对象摘要用于错误响应或 HEAD。
	if r.Method == http.MethodGet {
		if resource.BodyCacheControl != "" {
			w.Header().Set("Cache-Control", resource.BodyCacheControl)
		}
		if resource.ContentDigest != "" {
			w.Header().Set("Content-Digest", resource.ContentDigest)
		}
	}
	w.WriteHeader(http.StatusOK)
	writer := &streamWriter{Writer: w}
	written, copyErr := copyBody(writer, body, resource.Size)
	reason := streamFailure(r.Context(), copyErr, writer.err)
	// 二进制响应已经开始。中断只记诊断和审计，避免把 JSON 写进对象正文。
	if reason != "" {
		observability.RecordBinaryStreamError(r.Context(), resource.AuditTargetType, reason, written, resource.Size)
	}
	recordTransferAudit(r, audit, resource, written, copyErr)
}

func copyBody(w io.Writer, body io.ReadCloser, size int64) (int64, error) {
	defer body.Close()
	if size < 0 {
		return 0, errSizeMismatch
	}
	// 留下最后一个字节，确认对象长度后再发送，避免超长对象被截成看似完整的响应。
	prefix := max(size-1, 0)
	written, err := io.Copy(w, io.LimitReader(body, prefix))
	if err != nil {
		return written, err
	}
	if written != prefix {
		return written, errSizeMismatch
	}
	tailSize := size - prefix
	tail, err := io.ReadAll(io.LimitReader(body, tailSize+1))
	if err != nil {
		return written, err
	}
	if int64(len(tail)) != tailSize {
		return written, errSizeMismatch
	}
	if tailSize == 0 {
		return written, nil
	}
	n, err := w.Write(tail)
	return written + int64(n), err
}

type streamWriter struct {
	io.Writer
	err error
}

func (w *streamWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	w.err = err
	return n, err
}

func streamFailure(ctx context.Context, copyErr, writeErr error) string {
	switch {
	case copyErr == nil:
		return ""
	case errors.Is(ctx.Err(), context.Canceled) && (writeErr != nil || errors.Is(copyErr, context.Canceled)):
		return ""
	// 只有向客户端写入时的断连才排除。对象存储连接出现同样的错误仍需告警。
	case errors.Is(writeErr, syscall.EPIPE), errors.Is(writeErr, syscall.ECONNRESET):
		return ""
	case errors.Is(copyErr, errSizeMismatch), errors.Is(writeErr, http.ErrContentLength):
		return "size_mismatch"
	case writeErr != nil:
		return "response_write_failed"
	default:
		return "object_read_failed"
	}
}

func recordTransferAudit(r *http.Request, audit auth.AuditRecorder, resource binaryresource.Resource, written int64, copyErr error) {
	ctx := r.Context()
	user, _ := auth.UserFromContext(ctx)
	requestID := logger.RequestID(ctx)
	// 只有完整传输且访问日志已被接收，才可跳过同步封链。中断或无法归属的访问继续走原审计路径。
	if copyErr == nil && r.Method == http.MethodGet && resource.AuditMode == binaryresource.AuditModeAccessLog &&
		user.TenantID != "" && user.ID != "" && requestID != "" &&
		resource.AuditAction != "" && resource.AuditTargetType != "" && resource.AuditTargetID != "" {
		if logg, _ := ctx.Value(routineAccessLogKey{}).(*logger.Logger); logg != nil {
			err := logg.WriteEvent(ctx, "binary_resource_access", map[string]any{
				"event": "binary_resource_access", "log_stream": "system",
				"tenant_id": user.TenantID, "actor_id": user.ID, "action": resource.AuditAction,
				"target_type": resource.AuditTargetType, "target_id": resource.AuditTargetID,
				"bytes_sent": written,
			})
			if err == nil {
				return
			}
			logg.Error(ctx, "binary_resource_access_log_failed", nil)
		}
	}
	if audit == nil {
		return
	}
	event := auth.AuditEvent{
		TenantID: user.TenantID, ActorID: user.ID,
		Action: resource.AuditAction, TargetType: resource.AuditTargetType,
		TargetID: resource.AuditTargetID, Reason: resource.AuditReason,
		IPAddress: httpx.ClientIP(r), UserAgent: r.UserAgent(), RequestID: requestID,
	}
	if copyErr != nil {
		event.AfterValue = map[string]any{
			"transfer_status": "incomplete",
			"bytes_written":   written,
			"expected_bytes":  resource.Size,
		}
	}
	// 客户端断开也可能已经读取部分内容。保留租户上下文并限制同步审计的等待时间。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), transferAuditTimeout)
	defer cancel()
	auth.RecordAudit(ctx, audit, event)
}

func setContentHeaders(w http.ResponseWriter, resource binaryresource.Resource) {
	w.Header().Set("Content-Type", resource.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(resource.Size, 10))
	w.Header().Set("Content-Disposition", resource.Disposition)
}

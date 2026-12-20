package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/safego"
)

const (
	sseHeartbeatInterval = 15 * time.Second
	sseWriteTimeout      = 30 * time.Second
)

// SSEWriter 串行写出并刷新 SSE 帧。调用方应先完成鉴权和校验，
// 启动后只通过此类型写响应，退出处理器前调用 Close 等待心跳停止。
type SSEWriter struct {
	writer     http.ResponseWriter
	controller *http.ResponseController
	ctx        context.Context
	cancel     context.CancelCauseFunc
	stopped    <-chan error

	mu       sync.Mutex
	finished bool
}

// StartSSE 提交成功响应并启动心跳。连接写入失败时会取消流上下文。
func StartSSE(ctx context.Context, w http.ResponseWriter, cacheControl string, report safego.Reporter) (*SSEWriter, error) {
	return startSSE(ctx, w, cacheControl, sseHeartbeatInterval, report)
}

func startSSE(ctx context.Context, w http.ResponseWriter, cacheControl string, heartbeatInterval time.Duration, report safego.Reporter) (*SSEWriter, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	stream := &SSEWriter{
		writer:     w,
		controller: http.NewResponseController(w),
		ctx:        ctx,
		cancel:     cancel,
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("X-Accel-Buffering", "no")
	if err := stream.refreshDeadline(); err != nil {
		cancel(err)
		return nil, err
	}
	w.WriteHeader(http.StatusOK)
	if err := stream.controller.Flush(); err != nil {
		cancel(err)
		return nil, err
	}
	stream.stopped = safego.Go(ctx, report, "sse_heartbeat", func(context.Context) error {
		stream.keepAlive(heartbeatInterval)
		return nil
	}, func(err error) {
		// 心跳异常也终止本次流和上游生成，关闭时必须等它释放响应写锁。
		if err != nil {
			cancel(err)
		}
	})
	return stream, nil
}

// Context 在客户端断开或写入失败时取消，便于停止等待上游生成。
func (s *SSEWriter) Context() context.Context { return s.ctx }

// Close 停止心跳，并等待正在写出的帧结束后再交还响应所有权。
func (s *SSEWriter) Close() {
	s.cancel(nil)
	<-s.stopped
}

// WriteJSON 写出一条 JSON 事件。eventType 为空时只发 data 字段，
// terminal 为真时关闭后续帧的写入，避免客户端收到结束事件后再看到心跳。
func (s *SSEWriter) WriteJSON(eventType string, value any, terminal bool) error {
	if strings.ContainsAny(eventType, "\r\n") {
		return errors.New("invalid SSE event type")
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	frame := "data: " + string(encoded) + "\n\n"
	if eventType != "" {
		frame = "event: " + eventType + "\n" + frame
	}
	return s.write(frame, terminal)
}

func (s *SSEWriter) keepAlive(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if err := s.write(": keepalive\n\n", false); err != nil {
				return
			}
		}
	}
}

func (s *SSEWriter) write(frame string, terminal bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := context.Cause(s.ctx); err != nil {
		return err
	}
	if s.finished {
		return io.ErrClosedPipe
	}
	// 写入与刷新共用同一把锁，避免心跳把正文帧拆开。更新滚动截止时间，
	// 让正常长连接持续工作，同时限制代理或客户端停读时占用的时间。
	if err := s.refreshDeadline(); err != nil {
		s.cancel(err)
		return err
	}
	if _, err := io.WriteString(s.writer, frame); err != nil {
		s.cancel(err)
		return err
	}
	if err := s.controller.Flush(); err != nil {
		s.cancel(err)
		return err
	}
	s.finished = terminal
	return nil
}

func (s *SSEWriter) refreshDeadline() error {
	err := s.controller.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
	if errors.Is(err, http.ErrNotSupported) {
		return nil
	}
	return err
}

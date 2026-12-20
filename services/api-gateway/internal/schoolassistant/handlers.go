package schoolassistant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

type Handler struct {
	service      *Service
	conversation *ConversationService
}

func NewHandler(deps Dependencies) *Handler {
	// 公开搜索由同一 HTTP 入口编排正文读取；低层测试或其他调用方仍可显式注入读取器。
	if deps.Conversation.Search != nil && deps.Conversation.Reader == nil {
		deps.Conversation.Reader = NewPublicWebPageReaderWithOptions(PublicWebPageReaderOptions{
			DisableCoalescing: deps.Conversation.DisableCacheCoalescing,
			ReportPanic:       deps.Conversation.ReportPanic,
		})
	}
	service := NewService(deps)
	return &Handler{service: service, conversation: NewConversationService(service, deps.Conversation)}
}

func RegisterRoutes(mux *http.ServeMux, h *Handler, requireSchoolAdmin func(http.HandlerFunc) http.Handler) {
	mux.Handle("GET /api/v1/school-assistant/capabilities", requireSchoolAdmin(h.Capabilities))
	mux.Handle("POST /api/v1/school-assistant/queries/stream", requireSchoolAdmin(h.QueryStream))
	mux.Handle("POST /api/v1/school-assistant/conversations/stream", requireSchoolAdmin(h.ConversationStream))
}

func (h *Handler) Capabilities(w http.ResponseWriter, r *http.Request) {
	result, err := h.service.Capabilities(r.Context())
	if err != nil {
		writeQueryError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, result)
}

func (h *Handler) QueryStream(w http.ResponseWriter, r *http.Request) {
	var input QueryRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		httpx.Error(w, r, 400, "invalid_json", "请求必须为包含已知字段的 JSON 对象。")
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		httpx.Error(w, r, 400, "invalid_json", "请求只能包含一个 JSON 对象。")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	// 身份、业务权限及 body 中的考试 ID 均在 SSE 头之前验证；拒绝请求保持标准 HTTP 错误。
	prepared, err := h.service.prepare(ctx, input)
	if err != nil {
		writeQueryError(w, r, err)
		return
	}
	if ctx.Err() != nil {
		return
	}
	stream, err := httpx.StartSSE(r.Context(), w, "no-store", h.conversation.deps.ReportPanic)
	if err != nil {
		return
	}
	defer stream.Close()
	stopCancel := context.AfterFunc(stream.Context(), cancel)
	defer stopCancel()
	seq := 0
	started := time.Now()
	emit := func(event Event) error {
		seq = event.Seq
		if err := ctx.Err(); err != nil {
			return err
		}
		if event.Type == "done" {
			event.DurationMS = time.Since(started).Milliseconds()
		}
		return stream.WriteJSON(event.Type, event, event.Type == "done")
	}
	_, err = h.service.queryPrepared(ctx, prepared, emit)
	if err != nil && stream.Context().Err() == nil {
		code, message := "query_failed", "查询未完成，请重新查询。"
		if errors.Is(err, context.DeadlineExceeded) {
			code, message = "query_timeout", "查询超时，请稍后重试。"
		}
		writeAssistantStreamError(stream, Event{Type: "error", RequestID: prepared.request.RequestID, Seq: seq + 1, Code: code, Message: message, Retryable: true}, prepared.request.RequestID)
	}
}

// 末帧写失败时响应已开始，不能再写 HTTP 错误。仅记录请求号，避免传输错误包含内容。
func writeAssistantStreamError(stream *httpx.SSEWriter, event any, requestID string) {
	if err := stream.WriteJSON("error", event, true); err != nil {
		slog.WarnContext(stream.Context(), "school assistant terminal event write failed", "request_id", requestID)
	}
}

func writeQueryError(w http.ResponseWriter, r *http.Request, err error) {
	var rejection *queryError
	if errors.As(err, &rejection) {
		httpx.Error(w, r, rejection.status, rejection.code, rejection.message)
		return
	}
	httpx.Error(w, r, 503, "assistant_unavailable", "学校业务助手暂不可用。")
}

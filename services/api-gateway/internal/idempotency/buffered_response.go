package idempotency

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"time"
)

var errResponseTooLarge = errors.New("command response exceeds replay limit")

type bufferedResponse struct {
	dst     http.ResponseWriter
	header  http.Header
	status  int
	started bool
	limit   int
	body    bytes.Buffer
	err     error
}

func newBufferedResponse(dst http.ResponseWriter, limit int) *bufferedResponse {
	return &bufferedResponse{dst: dst, header: make(http.Header), status: http.StatusOK, limit: limit}
}

func (w *bufferedResponse) Header() http.Header { return w.header }

func (w *bufferedResponse) WriteHeader(status int) {
	if w.started {
		return
	}
	if status < 100 || status > 999 {
		panic(fmt.Sprintf("invalid WriteHeader code %d", status))
	}
	w.status = status
	w.started = true
}

func (w *bufferedResponse) Write(p []byte) (int, error) {
	if !w.started {
		if _, present := w.header["Content-Type"]; !present && w.header.Get("Transfer-Encoding") == "" {
			w.header.Set("Content-Type", http.DetectContentType(p))
		}
		w.WriteHeader(http.StatusOK)
	}
	if w.status < 200 || w.status == http.StatusNoContent || w.status == http.StatusNotModified {
		return 0, http.ErrBodyNotAllowed
	}
	if w.err != nil {
		return 0, w.err
	}
	if len(p) <= w.limit-w.body.Len() {
		return w.body.Write(p)
	}
	w.err = errResponseTooLarge
	return 0, w.err
}

// 命令完整响应必须等收据结果后才能发出。Flush 只确定状态，不能把缓冲区提前发给客户端。
func (w *bufferedResponse) Flush() { w.WriteHeader(http.StatusOK) }

func (w *bufferedResponse) SetReadDeadline(deadline time.Time) error {
	return http.NewResponseController(w.dst).SetReadDeadline(deadline)
}

func (w *bufferedResponse) SetWriteDeadline(deadline time.Time) error {
	return http.NewResponseController(w.dst).SetWriteDeadline(deadline)
}

func (w *bufferedResponse) send() {
	for key, values := range w.header {
		for _, value := range values {
			w.dst.Header().Add(key, value)
		}
	}
	w.dst.Header().Set("Idempotency-Replayed", "false")
	w.dst.WriteHeader(w.status)
	_, _ = w.dst.Write(w.body.Bytes())
}

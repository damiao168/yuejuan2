package httpx

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/safego"
)

func TestSSEHeartbeatsKeepAnIdleHTTPResponseOpen(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	finish := make(chan struct{})
	handlerError := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stream, err := startSSE(r.Context(), w, "no-store", 5*time.Millisecond, nil)
		if err != nil {
			handlerError <- err
			return
		}
		defer stream.Close()
		select {
		case <-r.Context().Done():
			return
		case <-finish:
		}
		if err := stream.WriteJSON("done", map[string]string{"answer": "已完成"}, true); err != nil {
			handlerError <- err
			return
		}
		handlerError <- stream.WriteJSON("late", nil, false)
	}))
	defer server.Close()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("unexpected SSE response headers: %v %v", response.StatusCode, response.Header)
	}
	scanner := bufio.NewScanner(response.Body)
	for range 2 {
		if !scanner.Scan() || scanner.Text() != ": keepalive" || !scanner.Scan() || scanner.Text() != "" {
			t.Fatalf("expected a complete heartbeat before the model answered: %q (%v)", scanner.Text(), scanner.Err())
		}
	}
	close(finish)
	var remaining []string
	for scanner.Scan() {
		remaining = append(remaining, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(strings.Join(remaining, "\n"), "event: done\ndata: {\"answer\":\"已完成\"}\n") {
		t.Fatalf("the response must end with the complete event and no later heartbeat: %q", remaining)
	}
	if err := <-handlerError; !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("a write after the final event must fail, got %v", err)
	}
}

func TestSSEHeartbeatWriteFailureCancelsGeneration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	writeErr := errors.New("connection closed during heartbeat")
	w := &failedSSEWriter{ResponseRecorder: httptest.NewRecorder(), err: writeErr}
	stream, err := startSSE(ctx, w, "no-cache", time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-stream.Context().Done()
	stream.Close()
	if err := context.Cause(stream.Context()); !errors.Is(err, writeErr) {
		t.Fatalf("generation should observe heartbeat write failure, got %v", err)
	}
	if len(w.deadlines) != 2 || w.deadlines[1].Before(w.deadlines[0]) {
		t.Fatalf("initial flush and heartbeat should refresh the deadline, got %v", w.deadlines)
	}
	if body := w.Body.String(); body != "" {
		t.Fatalf("a failed write must not produce a business event, body=%q", body)
	}
}

type panicSSEWriter struct{ *httptest.ResponseRecorder }

func (panicSSEWriter) WriteString(string) (int, error) { panic("synthetic private frame") }

func TestSSEHeartbeatPanicCancelsGenerationAndReleasesWriter(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	w := panicSSEWriter{httptest.NewRecorder()}
	reports := make(chan string, 1)
	stream, err := startSSE(ctx, w, "no-cache", time.Millisecond, func(_ context.Context, name, stack string) {
		if stack == "" || strings.Contains(stack, "synthetic private frame") {
			t.Error("heartbeat panic report did not preserve the payload boundary")
		}
		reports <- name
	})
	if err != nil {
		t.Fatal(err)
	}
	<-stream.Context().Done()
	select {
	case <-stream.stopped:
	case <-ctx.Done():
		t.Fatal("heartbeat did not stop and release its writer")
	}
	stream.Close()
	if !errors.Is(context.Cause(stream.Context()), safego.ErrPanic) || !errors.Is(stream.WriteJSON("late", nil, false), safego.ErrPanic) {
		t.Fatal("writing after a heartbeat panic must fail with the original cause")
	}
	select {
	case report := <-reports:
		if report != "sse_heartbeat" {
			t.Fatalf("unexpected report for %s", report)
		}
	default:
		t.Fatal("missing heartbeat panic report")
	}
}

type failedSSEWriter struct {
	*httptest.ResponseRecorder
	err       error
	deadlines []time.Time
}

func (w *failedSSEWriter) Write([]byte) (int, error) { return 0, w.err }

func (w *failedSSEWriter) WriteString(string) (int, error) { return 0, w.err }

func (w *failedSSEWriter) SetWriteDeadline(deadline time.Time) error {
	w.deadlines = append(w.deadlines, deadline)
	return nil
}

package schoolassistant

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

type assistantTerminalFaultWriter struct {
	*httptest.ResponseRecorder
	attempted int
}

func (w *assistantTerminalFaultWriter) Write(data []byte) (int, error) {
	return w.WriteString(string(data))
}

func (w *assistantTerminalFaultWriter) WriteString(string) (int, error) {
	w.attempted++
	return 0, errors.New("synthetic-private-response")
}

func TestAssistantTerminalErrorWriteFailureIsObservableWithoutResponseContent(t *testing.T) {
	var logs bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(original) })

	writer := &assistantTerminalFaultWriter{ResponseRecorder: httptest.NewRecorder()}
	stream, err := httpx.StartSSE(t.Context(), writer, "no-store", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()

	const requestID = "bf559515-53f8-4c97-bd5d-7f6e74cc13d2"
	writeAssistantStreamError(stream, Event{Type: "error", RequestID: requestID, Message: "synthetic-private-message"}, requestID)
	if stream.Context().Err() == nil || writer.attempted != 1 || writer.Body.Len() != 0 {
		t.Fatalf("terminal frame failure did not stop the SSE transport: writes=%d bytes=%d", writer.attempted, writer.Body.Len())
	}
	output := logs.String()
	if !strings.Contains(output, "school assistant terminal event write failed") || !strings.Contains(output, requestID) ||
		strings.Contains(output, "synthetic-private") {
		t.Fatalf("unexpected terminal stream diagnostic: %s", output)
	}
}

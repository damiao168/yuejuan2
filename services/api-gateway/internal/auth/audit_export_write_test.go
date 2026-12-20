package auth

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/logger"
)

type partialAuditExportResponse struct {
	*httptest.ResponseRecorder
	err    error
	writes int
}

func (w *partialAuditExportResponse) Write(data []byte) (int, error) {
	w.writes++
	return len(data) / 2, w.err
}

func TestAuditExportResponseWriteFailureIsLoggedAfterHeaders(t *testing.T) {
	for _, test := range []struct {
		name     string
		writeErr error
		wantErr  error
	}{
		{name: "closed pipe", writeErr: io.ErrClosedPipe, wantErr: io.ErrClosedPipe},
		{name: "short write", wantErr: io.ErrShortWrite},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			previous := auditFailureLogger
			auditFailureLogger = logger.New(&output, "error")
			t.Cleanup(func() { auditFailureLogger = previous })

			store := NewMemoryStore()
			user := User{TenantID: "tenant", ID: "actor"}
			if err := store.Audit(t.Context(), AuditEvent{TenantID: user.TenantID, ActorID: user.ID, Action: "synthetic", Reason: "private-export-marker"}); err != nil {
				t.Fatal(err)
			}
			ctx := WithUser(logger.WithRequestID(t.Context(), "request"), user)
			request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/audit-logs/export", nil)
			response := &partialAuditExportResponse{ResponseRecorder: httptest.NewRecorder(), err: test.writeErr}
			NewHandler(store, time.Hour).ExportAudits(response, request)

			if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "text/csv; charset=utf-8" || response.writes != 1 {
				t.Fatalf("started CSV response changed after write failure: status=%d headers=%v writes=%d", response.Code, response.Header(), response.writes)
			}
			if audits := store.Audits(); len(audits) != 2 || audits[1].Action != "audit.exported" {
				t.Fatalf("export attempt lost its audit event: %+v", audits)
			}
			var event map[string]any
			if err := json.Unmarshal(output.Bytes(), &event); err != nil || event["message"] != "audit_export_response_write_failed" ||
				event["tenant_id"] != user.TenantID || event["actor_id"] != user.ID || event["request_id"] != "request" ||
				event["error"] != test.wantErr.Error() || strings.Contains(output.String(), "private-export-marker") {
				t.Fatalf("missing safe export failure diagnostic: %s, error=%v", output.String(), err)
			}
		})
	}
}

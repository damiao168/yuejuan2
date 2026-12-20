package binaryresourcehttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/binaryresource"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/observability"
)

func TestServeRoutineAccessRecordsAttributionWithoutStrongAudit(t *testing.T) {
	for _, tc := range []struct {
		name, requestID string
		mode            binaryresource.AuditMode
		enabled         bool
		writer          io.Writer
		wantAccessLog   bool
	}{
		{name: "disabled by default", requestID: "req-image-1", mode: binaryresource.AuditModeAccessLog},
		{name: "explicit routine access", requestID: "req-image-1", mode: binaryresource.AuditModeAccessLog, enabled: true, wantAccessLog: true},
		{name: "privileged download", requestID: "req-image-1", mode: binaryresource.AuditModeStrongCompliance, enabled: true},
		{name: "missing request id", mode: binaryresource.AuditModeAccessLog, enabled: true},
		{name: "log destination failure", requestID: "req-image-1", mode: binaryresource.AuditModeAccessLog, enabled: true, writer: failingAccessLogWriter{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			var sink io.Writer = &logs
			if tc.writer != nil {
				sink = tc.writer
			}
			audit := auth.NewMemoryStore()
			resource := binaryresource.Resource{
				Size: 3, AuditMode: tc.mode, AuditAction: "segment.image_viewed",
				AuditTargetType: "answer_segment", AuditTargetID: "segment-1",
				Open: func(context.Context) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("png")), nil },
			}
			var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { Serve(w, r, resource, audit) })
			if tc.enabled {
				handler = WithRoutineAccessLog(handler, logger.New(sink, "error"))
			}
			req := httptest.NewRequest(http.MethodGet, "/image", nil)
			ctx := auth.WithUser(logger.WithRequestID(req.Context(), tc.requestID), auth.User{ID: "grader-1", TenantID: "tenant-1"})
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req.WithContext(ctx))
			if rec.Code != http.StatusOK || rec.Body.String() != "png" {
				t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
			}
			events := audit.Audits()
			if !tc.wantAccessLog {
				if len(events) != 1 || events[0].TargetID != resource.AuditTargetID || logs.Len() != 0 {
					t.Fatalf("expected strong audit: events=%+v logs=%s", events, &logs)
				}
				return
			}
			var event map[string]any
			if len(events) != 0 || json.Unmarshal(logs.Bytes(), &event) != nil ||
				event["event"] != "binary_resource_access" || event["tenant_id"] != "tenant-1" || event["actor_id"] != "grader-1" ||
				event["action"] != resource.AuditAction || event["target_type"] != resource.AuditTargetType || event["target_id"] != resource.AuditTargetID ||
				event["request_id"] != tc.requestID || event["bytes_sent"] != float64(3) {
				t.Fatalf("unexpected access event: strong_audits=%+v logs=%s", events, &logs)
			}
		})
	}
}

type failingAccessLogWriter struct{}

func (failingAccessLogWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestServeImageConditionalsDoNotOpenOrAudit(t *testing.T) {
	opened := 0
	resource := binaryresource.Resource{
		ContentType: "image/png", Size: 3, Disposition: `inline; filename="segment.png"`,
		ETag: `"sha256:crop"`, CacheControl: "private, no-cache", AllowHead: true,
		Open: func(context.Context) (io.ReadCloser, error) {
			opened++
			return io.NopCloser(strings.NewReader("png")), nil
		},
		AuditAction: "segment.image_viewed", AuditTargetType: "answer_segment", AuditTargetID: "segment-1",
	}
	audit := auth.NewMemoryStore()
	for _, test := range []struct {
		method string
		etag   string
		status int
	}{{http.MethodGet, resource.ETag, http.StatusNotModified}, {http.MethodHead, "", http.StatusOK}} {
		req := httptest.NewRequest(test.method, "/image", nil)
		req.Header.Set("If-None-Match", test.etag)
		rec := httptest.NewRecorder()
		Serve(rec, req, resource, audit)
		if rec.Code != test.status || opened != 0 || len(audit.Audits()) != 0 {
			t.Fatalf("method %s: status=%d opened=%d audits=%d", test.method, rec.Code, opened, len(audit.Audits()))
		}
		if rec.Header().Get("Cache-Control") != "private, no-cache" || rec.Header().Get("ETag") != resource.ETag {
			t.Fatalf("method %s: conditional headers changed", test.method)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/image", nil)
	req = req.WithContext(auth.WithUser(req.Context(), auth.User{ID: "grader-1", TenantID: "tenant-1"}))
	rec := httptest.NewRecorder()
	Serve(rec, req, resource, audit)
	if rec.Code != http.StatusOK || rec.Body.String() != "png" || opened != 1 {
		t.Fatalf("image response: status=%d body=%q opened=%d", rec.Code, rec.Body.String(), opened)
	}
	events := audit.Audits()
	if len(events) != 1 || events[0].Action != "segment.image_viewed" || events[0].TenantID != "tenant-1" {
		t.Fatalf("image audit changed: %#v", events)
	}
}

func TestServeOpenFailureReturnsJSONWithoutObjectHeaders(t *testing.T) {
	resource := binaryresource.Resource{
		ContentType: "image/png", Size: 3, Disposition: `inline; filename="secret.png"`,
		ETag: `"sha256:crop"`, ContentDigest: "sha-256=:test:", BodyCacheControl: "private, no-store",
		Open: func(context.Context) (io.ReadCloser, error) {
			return nil, errors.New("private storage failure")
		},
		OpenErrorMessage: "failed to read image",
	}
	req := httptest.NewRequest(http.MethodGet, "/image", nil)
	rec := httptest.NewRecorder()
	audit := auth.NewMemoryStore()
	Serve(rec, req, resource, audit)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "object_storage_failed") || len(audit.Audits()) != 0 {
		t.Fatalf("status=%d body=%q audits=%v", rec.Code, rec.Body.String(), audit.Audits())
	}
	for _, header := range []string{"Content-Length", "Content-Disposition", "Content-Digest"} {
		if got := rec.Header().Get(header); got != "" {
			t.Errorf("%s on JSON error = %q", header, got)
		}
	}
}

func TestServeIncompleteTransferKeepsBinaryResponseAndRecordsOutcome(t *testing.T) {
	for _, tc := range []struct {
		name      string
		data      string
		readErr   error
		writeErr  error
		wantBody  string
		wantCount bool
	}{
		{name: "short clean EOF", data: "pn", wantBody: "pn", wantCount: true},
		{name: "oversized object", data: "png-smuggled", wantBody: "pn", wantCount: true},
		{name: "storage connection failure", data: "pn", readErr: syscall.EPIPE, wantBody: "pn", wantCount: true},
		{name: "response write failure", data: "png", writeErr: io.ErrShortWrite, wantCount: true},
		{name: "client disconnect", data: "png", writeErr: syscall.EPIPE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &testBody{Reader: strings.NewReader(tc.data), readErr: tc.readErr}
			resource := binaryresource.Resource{
				ContentType: "image/png", Size: 3, ContentDigest: "sha-256=:test:", BodyCacheControl: "private, no-store, no-transform",
				Open:        func(context.Context) (io.ReadCloser, error) { return source, nil },
				AuditMode:   binaryresource.AuditModeAccessLog,
				AuditAction: "file.downloaded", AuditTargetType: "file_asset", AuditTargetID: "asset-1",
			}
			req := httptest.NewRequest(http.MethodGet, "/file", nil)
			ctx, cancel := context.WithCancel(auth.WithUser(logger.WithRequestID(req.Context(), "req-transfer"), auth.User{ID: "worker-1", TenantID: "tenant-1"}))
			defer cancel()
			req = req.WithContext(ctx)
			rec := httptest.NewRecorder()
			writer := &testResponseWriter{ResponseRecorder: rec, err: tc.writeErr}
			if tc.writeErr == syscall.EPIPE {
				writer.onFailure = cancel
			}
			audits := 0
			audit := auditRecorderFunc(func(ctx context.Context, event auth.AuditEvent) error {
				audits++
				if !source.closed || ctx.Err() != nil || event.TenantID != "tenant-1" ||
					event.Action != "file.downloaded" || event.TargetID != "asset-1" ||
					event.AfterValue["transfer_status"] != "incomplete" ||
					event.AfterValue["bytes_written"] != int64(len(tc.wantBody)) ||
					event.AfterValue["expected_bytes"] != int64(3) {
					t.Errorf("closed=%v context error=%v audit=%+v", source.closed, ctx.Err(), event)
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Error("audit has no deadline")
				}
				return nil
			})
			registry := observability.NewRegistry()
			var logs bytes.Buffer
			serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Serve(w, r, resource, audit)
			})
			registry.Middleware()(WithRoutineAccessLog(serve, logger.New(&logs, "error"))).ServeHTTP(writer, req)

			if rec.Code != http.StatusOK || rec.Body.String() != tc.wantBody || audits != 1 || logs.Len() != 0 {
				t.Fatalf("status=%d body=%q audits=%d logs=%s", rec.Code, rec.Body.String(), audits, &logs)
			}
			if rec.Header().Get("Content-Length") != "3" ||
				rec.Header().Get("Cache-Control") != resource.BodyCacheControl ||
				rec.Header().Get("Content-Digest") != resource.ContentDigest {
				t.Fatalf("binary headers changed: %v", rec.Header())
			}
			metrics := httptest.NewRecorder()
			registry.ServeHTTP(metrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
			observed := strings.Contains(metrics.Body.String(), `edugrade_binary_stream_errors_total{resource_type="file_asset"} 1`)
			if observed != tc.wantCount {
				t.Errorf("recorded stream error = %v, want %v", observed, tc.wantCount)
			}
		})
	}
}

func TestServeOversizedObjectIsIncompleteOnTheWire(t *testing.T) {
	resource := binaryresource.Resource{
		ContentType: "image/png", Size: 3,
		Open: func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("pngextra")), nil
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Serve(w, r, resource, nil)
	}))
	defer server.Close()
	resp, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	// HTTP 客户端应识别声明长度与实际正文不符，不能把超长对象缓存成成功的短对象。
	body, err := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || resp.ContentLength != 3 || string(body) != "pn" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("status=%d length=%d body=%q error=%v", resp.StatusCode, resp.ContentLength, body, err)
	}
}

func TestServeRequiresAuditBeforeWritingPrivateExport(t *testing.T) {
	for _, tc := range []struct {
		name, method, etag  string
		auditFails          bool
		want                int
		wantOpen, wantAudit bool
	}{
		{name: "authorized", method: http.MethodGet, want: http.StatusOK, wantOpen: true, wantAudit: true},
		{name: "audit unavailable", method: http.MethodGet, auditFails: true, want: http.StatusServiceUnavailable, wantOpen: true, wantAudit: true},
		{name: "metadata only", method: http.MethodHead, want: http.StatusOK},
		{name: "unchanged", method: http.MethodGet, etag: "synthetic", want: http.StatusNotModified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const content = "private file contents"
			body := &testBody{Reader: strings.NewReader(content)}
			r := httptest.NewRequest(tc.method, "/", nil)
			r.Header.Set("If-None-Match", tc.etag)
			w := httptest.NewRecorder()
			opened, audited := false, false
			Serve(w, r, binaryresource.Resource{
				ContentType: "application/octet-stream", Size: int64(len(content)), ETag: "synthetic", AllowHead: true,
				Open: func(context.Context) (io.ReadCloser, error) {
					opened = true
					return body, nil
				},
				BeforeBody: func(context.Context) error {
					if !opened || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "" {
						t.Fatal("audit must happen after open and before writing the object response")
					}
					audited = true
					if tc.auditFails {
						return errors.New("synthetic audit failure")
					}
					return nil
				},
			}, nil)
			if w.Code != tc.want || opened != tc.wantOpen || audited != tc.wantAudit || body.closed != tc.wantOpen {
				t.Fatalf("status=%d opened=%t audited=%t closed=%t", w.Code, opened, audited, body.closed)
			}
			if audited && !tc.auditFails && w.Body.String() != content {
				t.Fatalf("missing file: %q", w.Body.String())
			}
			if tc.auditFails && (strings.Contains(w.Body.String(), content) || w.Header().Get("ETag") != "" ||
				!strings.Contains(w.Body.String(), "binary_resource_audit_unavailable")) {
				t.Fatalf("unaudited file disclosed or missing error: %v %s", w.Header(), w.Body)
			}
		})
	}
}

type auditRecorderFunc func(context.Context, auth.AuditEvent) error

func (a auditRecorderFunc) Audit(ctx context.Context, event auth.AuditEvent) error {
	return a(ctx, event)
}

type testBody struct {
	io.Reader
	readErr error
	closed  bool
}

func (b *testBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF && b.readErr != nil {
		return n, b.readErr
	}
	return n, err
}

func (b *testBody) Close() error {
	b.closed = true
	return nil
}

type testResponseWriter struct {
	*httptest.ResponseRecorder
	err       error
	onFailure func()
}

func (w *testResponseWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		if w.onFailure != nil {
			w.onFailure()
		}
		return 0, w.err
	}
	return w.ResponseRecorder.Write(p)
}

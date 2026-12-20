package idempotency

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

func TestMiddlewareReplaysAndRejectsChangedRequest(t *testing.T) {
	store := NewMemoryStore()
	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/exams", Middleware(store, Options{Enforce: true})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"exam-1"}`))
	})))
	request := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/exams", strings.NewReader(body))
		req.Header.Set(Header, "request-1")
		req = req.WithContext(auth.WithUser(context.Background(), auth.User{ID: "actor-1", TenantID: "tenant-1"}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	first := request(`{"name":"A"}`)
	second := request(`{"name":"A"}`)
	conflict := request(`{"name":"B"}`)
	if first.Code != http.StatusCreated || second.Code != http.StatusCreated || second.Header().Get("Idempotency-Replayed") != "true" || calls.Load() != 1 {
		t.Fatalf("unexpected replay: first=%d second=%d calls=%d", first.Code, second.Code, calls.Load())
	}
	if conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), "idempotency_key_reused_with_different_request") {
		t.Fatalf("changed request must conflict: %d %s", conflict.Code, conflict.Body.String())
	}
}

func TestWorkerFailureAliasReplaysLegacyReceipt(t *testing.T) {
	store := NewMemoryStore()
	var calls int
	handler := Middleware(store, Options{Enforce: true})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusNoContent)
	}))
	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/internal/worker/tasks/{taskId}/fail", handler)
	mux.Handle("POST /api/v1/internal/worker/tasks/{taskId}/failure", handler)
	send := func(path, key, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/internal/worker/tasks/"+path, strings.NewReader(body))
		req.Header.Set(Header, key)
		req = req.WithContext(auth.WithUser(req.Context(), auth.User{ID: "worker-user", TenantID: "tenant-1"}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	for _, name := range []string{"fail", "failure"} {
		rec := send("task-1/"+name, "", "{}")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "idempotency_key_required") {
			t.Fatalf("%s must require a key: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	const key = "task-1-failure"
	const body = `{"lease_token":"lease-1","error_code":"timeout"}`
	// 先通过旧路径保存收据，然后模拟升级后换路径的同一次重试。路径归一化仍要区分任务、查询参数和请求体。
	if rec := send("task-1/fail?attempt=1", key, body); rec.Code != http.StatusNoContent {
		t.Fatalf("legacy failure: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send("task-1/failure?attempt=1", key, body); rec.Code != http.StatusNoContent || rec.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("canonical path must replay legacy failure: %d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"task-2/failure?attempt=1", "task-1/failure?attempt=2"} {
		if rec := send(path, key, body); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "idempotency_key_reused_with_different_request") {
			t.Fatalf("distinct request %s must conflict: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	if rec := send("task-1/failure?attempt=1", key, `{"lease_token":"lease-2","error_code":"timeout"}`); rec.Code != http.StatusConflict {
		t.Fatalf("different lease must conflict: %d %s", rec.Code, rec.Body.String())
	}
	if calls != 1 {
		t.Fatalf("failure executed %d times, want one", calls)
	}
}

func TestPageProcessingUploadsCheckCurrentLeaseInsteadOfGenericReceipt(t *testing.T) {
	for _, test := range []struct {
		pattern string
		url     string
	}{
		{prepareCaptureDecodeUploadRoute, "/api/v1/internal/capture/files/file/upload-intents"},
		{commitCaptureDecodeUploadRoute, "/api/v1/internal/capture/files/file/upload-intents/intent/commit"},
		{prepareRegistrationUploadRoute, "/api/v1/internal/page-registration-runs/run/upload-intents"},
		{commitRegistrationUploadRoute, "/api/v1/internal/page-registration-runs/run/upload-intents/intent/commit"},
	} {
		t.Run(test.pattern, func(t *testing.T) {
			calls := 0
			mux := http.NewServeMux()
			mux.Handle(test.pattern, Middleware(NewMemoryStore(), Options{Enforce: true})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				if calls == 1 {
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{"upload_url":"https://storage.example.invalid/ticket"}`))
					return
				}
				w.WriteHeader(http.StatusForbidden)
			})))
			send := func() *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodPost, test.url, strings.NewReader(`{"lease_token":"lease"}`))
				req.Header.Set(Header, "same-command")
				req = req.WithContext(auth.WithUser(req.Context(), auth.User{ID: "worker", TenantID: "tenant"}))
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				return rec
			}
			// 旧租约刚好失效时，同一个通用幂等键必须再次进入租约校验。
			first, again := send(), send()
			if first.Code != http.StatusCreated || again.Code != http.StatusForbidden ||
				again.Header().Get("Idempotency-Replayed") != "" || calls != 2 {
				t.Fatalf("request skipped the current lease: first=%d replay=%d calls=%d", first.Code, again.Code, calls)
			}
		})
	}
}

func TestReadDownloadDoesNotBufferOrReplay(t *testing.T) {
	// 读请求即使带幂等键，也要直接获取文件，响应上限与通用收据存储均不适用。
	data := strings.Repeat("report,row\n", 32)
	var calls int
	handler := Middleware(nil, Options{Enforce: true, MaxResponseBytes: 8})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "text/csv")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, data)
		}
	}))
	for _, method := range []string{http.MethodGet, http.MethodGet, http.MethodHead} {
		request := httptest.NewRequest(method, "/download", nil)
		request.Header.Set(Header, "shared-key")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK || response.Header().Get("Idempotency-Replayed") != "" {
			t.Fatalf("unexpected %s download status %d or replay: %v", method, response.Code, response.Header())
		}
		if method == http.MethodGet && response.Body.String() != data {
			t.Fatalf("GET returned %d bytes, want %d", response.Body.Len(), len(data))
		}
	}
	if calls != 3 {
		t.Fatalf("download called %d times, want each request to reach handler", calls)
	}
}

func TestRecoverableCommandPersistsImmutableRequestBody(t *testing.T) {
	store := NewMemoryStore()
	const route = "POST /api/v1/exams/{examId}/publish"
	const requestBody = `{"reason":"approved","private_note":"teacher only"}`
	mux := http.NewServeMux()
	mux.Handle(route, Middleware(store, Options{Enforce: true})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != requestBody {
			t.Fatalf("handler received body=%q err=%v", body, err)
		}
		w.WriteHeader(http.StatusNoContent)
	})))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/exams/exam-1/publish", strings.NewReader(requestBody))
	req.Header.Set(Header, "publish-command-1")
	req = req.WithContext(auth.WithUser(context.Background(), auth.User{ID: "actor-1", TenantID: "tenant-1"}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("publish command status=%d body=%s", rec.Code, rec.Body.String())
	}
	key := memoryKey(BeginInput{TenantID: "tenant-1", ActorID: "actor-1", Method: http.MethodPost, Route: route, Key: "publish-command-1"})
	store.mu.Lock()
	record := cloneRecord(store.records[key].record)
	store.mu.Unlock()
	if string(record.RequestBody) != requestBody {
		t.Fatalf("persisted request body=%q want=%q", record.RequestBody, requestBody)
	}
}

func TestJSONCommandsRejectOversizedBodyBeforeReservation(t *testing.T) {
	for _, path := range []string{"/api/v1/exam-sessions", "/api/v1/exams"} {
		t.Run(path, func(t *testing.T) {
			store := NewMemoryStore()
			mux := http.NewServeMux()
			mux.Handle("POST "+path, Middleware(store, Options{Enforce: true})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				t.Fatal("oversized command reached the handler")
			})))
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(strings.Repeat(" ", maxPersistedCommandBodyBytes+1)))
			req.Header.Set(Header, "too-large")
			req = req.WithContext(auth.WithUser(req.Context(), auth.User{ID: "actor-1", TenantID: "tenant-1"}))
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, req)
			if response.Code != http.StatusRequestEntityTooLarge || len(store.records) != 0 {
				t.Fatalf("oversized command status=%d records=%d: %s", response.Code, len(store.records), response.Body)
			}
		})
	}
}

func TestLargeCaptureChunkKeepsExactRequestBytes(t *testing.T) {
	const path = "/api/v1/capture/uploads/upload-1/chunks"
	content := bytes.Repeat([]byte{0x00, 0xff}, maxPersistedCommandBodyBytes/2+1)
	var calls int
	mux := http.NewServeMux()
	mux.Handle("PUT /api/v1/capture/uploads/{id}/chunks", Middleware(NewMemoryStore(), Options{Enforce: true})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		data, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(data, content) {
			t.Fatalf("capture chunk length=%d err=%v", len(data), err)
		}
		w.WriteHeader(http.StatusNoContent)
	})))
	for _, wantReplayed := range []string{"false", "true"} {
		req := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(content))
		req.Header.Set(Header, "capture-chunk")
		req = req.WithContext(auth.WithUser(req.Context(), auth.User{ID: "actor-1", TenantID: "tenant-1"}))
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, req)
		if response.Code != http.StatusNoContent || response.Header().Get("Idempotency-Replayed") != wantReplayed || calls != 1 {
			t.Fatalf("chunk status=%d replay=%q calls=%d: %s", response.Code, response.Header().Get("Idempotency-Replayed"), calls, response.Body)
		}
	}
}

func TestLargeMultipartCommandKeepsOriginalBodyForHandler(t *testing.T) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "document.bin")
	if err != nil {
		t.Fatal(err)
	}
	content := strings.Repeat("a", maxPersistedCommandBodyBytes+1)
	if _, err := io.WriteString(part, content); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}

	var calls int
	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/files", Middleware(NewMemoryStore(), Options{Enforce: true})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatal(err)
		}
		part, err := reader.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(part)
		if err != nil || string(data) != content {
			t.Fatalf("multipart body length=%d err=%v", len(data), err)
		}
		w.WriteHeader(http.StatusCreated)
	})))
	for _, wantReplayed := range []string{"false", "true"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/files", bytes.NewReader(body.Bytes()))
		req.Header.Set(Header, "large-file")
		req.Header.Set("Content-Type", form.FormDataContentType())
		req = req.WithContext(auth.WithUser(req.Context(), auth.User{ID: "actor-1", TenantID: "tenant-1"}))
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, req)
		if response.Code != http.StatusCreated || response.Header().Get("Idempotency-Replayed") != wantReplayed || calls != 1 {
			t.Fatalf("multipart status=%d replay=%q calls=%d: %s", response.Code, response.Header().Get("Idempotency-Replayed"), calls, response.Body)
		}
	}
}

type controlledResponseWriter struct {
	*httptest.ResponseRecorder
	readDeadline, writeDeadline time.Time
}

func (w *controlledResponseWriter) SetReadDeadline(value time.Time) error {
	w.readDeadline = value
	return nil
}

func (w *controlledResponseWriter) SetWriteDeadline(value time.Time) error {
	w.writeDeadline = value
	return nil
}

func TestCommandResponseControllerKeepsBodyBuffered(t *testing.T) {
	response := &controlledResponseWriter{ResponseRecorder: httptest.NewRecorder()}
	deadline := time.Now().Add(time.Minute)
	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/exams", Middleware(NewMemoryStore(), Options{Enforce: true})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		controller := http.NewResponseController(w)
		if err := controller.SetReadDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		if err := controller.SetWriteDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, "created")
		if err := controller.Flush(); err != nil || response.Flushed || response.Body.Len() != 0 {
			t.Fatalf("Flush exposed an unpersisted response: body=%q flushed=%t err=%v", response.Body, response.Flushed, err)
		}
	})))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/exams", nil)
	req.Header.Set(Header, "buffered-response")
	req = req.WithContext(auth.WithUser(req.Context(), auth.User{ID: "actor-1", TenantID: "tenant-1"}))
	mux.ServeHTTP(response, req)
	if !response.readDeadline.Equal(deadline) || !response.writeDeadline.Equal(deadline) || response.Code != http.StatusOK || response.Body.String() != "created" {
		t.Fatalf("read deadline=%v write deadline=%v status=%d body=%q", response.readDeadline, response.writeDeadline, response.Code, response.Body)
	}
}

func TestRecentAuthenticationChallengeDoesNotConsumeCommandKey(t *testing.T) {
	store := NewMemoryStore()
	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/exams/{examId}/publish", Middleware(store, Options{Enforce: true})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusPreconditionRequired)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})))
	request := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/exams/exam-1/publish", strings.NewReader(`{"expected_revision":1}`))
		req.Header.Set(Header, "publish-after-step-up")
		req = req.WithContext(auth.WithUser(context.Background(), auth.User{ID: "actor-1", TenantID: "tenant-1"}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	first := request()
	second := request()
	if first.Code != http.StatusPreconditionRequired || second.Code != http.StatusNoContent || calls.Load() != 2 {
		t.Fatalf("recent-auth challenge must release the command key: first=%d second=%d calls=%d", first.Code, second.Code, calls.Load())
	}
}

func TestMemoryStoreAllowsOnlyExplicitStaleTakeover(t *testing.T) {
	store := NewMemoryStore()
	ctx := t.Context()
	input := BeginInput{
		TenantID: "tenant-1", ActorID: "actor-1", Method: http.MethodPost, Route: "/api/v1/exam-sessions",
		Key: "stable-command-1", RequestHash: "hash-1", ExpiresAt: time.Now().UTC().Add(time.Hour),
	}
	original, execute, err := store.Begin(ctx, input)
	if err != nil || !execute {
		t.Fatalf("initial begin: execute=%v err=%v", execute, err)
	}
	if _, _, err := store.Begin(ctx, input); !errors.Is(err, ErrInProgress) {
		t.Fatalf("active reservation must not be stolen: %v", err)
	}
	takeover := input
	takeover.AllowTakeover = true
	takeover.StaleBefore = time.Now().UTC().Add(time.Minute)
	reclaimed, execute, err := store.Begin(ctx, takeover)
	if err != nil || !execute {
		t.Fatalf("explicit stale reservation should be recoverable: execute=%v err=%v", execute, err)
	}
	// 接管前后的指纹相同。旧执行者晚到时，不能完成或释放当前预留。
	oldOwner := input.WithReservation(original)
	if err := store.Complete(ctx, oldOwner, http.StatusCreated, nil, []byte("obsolete")); !errors.Is(err, ErrKeyConflict) {
		t.Fatalf("late completion must be rejected: %v", err)
	}
	if err := store.Abort(ctx, oldOwner); err != nil {
		t.Fatalf("late abort must be a no-op: %v", err)
	}
	if _, _, err := store.Begin(ctx, input); !errors.Is(err, ErrInProgress) {
		t.Fatalf("late operations disturbed current reservation: %v", err)
	}
	currentOwner := takeover.WithReservation(reclaimed)
	if err := store.Complete(ctx, currentOwner, http.StatusCreated, nil, []byte("current")); err != nil {
		t.Fatalf("current owner could not complete: %v", err)
	}
	if err := store.Abort(ctx, currentOwner); err != nil {
		t.Fatalf("abort after completion must be a no-op: %v", err)
	}
	replay, execute, err := store.Begin(ctx, input)
	if err != nil || execute || replay.ResponseStatus != http.StatusCreated || string(replay.ResponseBody) != "current" {
		t.Fatalf("current receipt was not preserved: record=%#v execute=%v err=%v", replay, execute, err)
	}
}

func TestExpiredProcessingReservationRetainsOriginalFingerprint(t *testing.T) {
	store := NewMemoryStore()
	input := BeginInput{
		TenantID: "tenant-1", ActorID: "actor-1", Method: http.MethodPost, Route: "/api/v1/exams/{examId}/publish",
		Key: "stable-command", RequestHash: "original-hash", ExpiresAt: time.Now().UTC().Add(-time.Hour),
	}
	if _, execute, err := store.Begin(context.Background(), input); err != nil || !execute {
		t.Fatalf("initial begin: execute=%v err=%v", execute, err)
	}
	changed := input
	changed.RequestHash = "changed-hash"
	changed.ExpiresAt = time.Now().UTC().Add(time.Hour)
	changed.AllowTakeover = true
	changed.StaleBefore = time.Now().UTC().Add(time.Minute)
	if _, _, err := store.Begin(context.Background(), changed); !errors.Is(err, ErrKeyConflict) {
		t.Fatalf("expired processing fingerprint was discarded: %v", err)
	}
	input.ExpiresAt = changed.ExpiresAt
	input.AllowTakeover = true
	input.StaleBefore = changed.StaleBefore
	if _, execute, err := store.Begin(context.Background(), input); err != nil || !execute {
		t.Fatalf("original frozen request could not take over: execute=%v err=%v", execute, err)
	}
}

func TestExpiredNonRecoverableReservationKeepsLegacyTTLBehavior(t *testing.T) {
	store := NewMemoryStore()
	input := BeginInput{
		TenantID: "tenant-1", ActorID: "actor-1", Method: http.MethodPost, Route: "/api/v1/files",
		Key: "legacy-command", RequestHash: "original", ExpiresAt: time.Now().UTC().Add(-time.Hour),
	}
	if _, execute, err := store.Begin(context.Background(), input); err != nil || !execute {
		t.Fatalf("initial legacy begin: execute=%v err=%v", execute, err)
	}
	input.RequestHash = "replacement"
	input.ExpiresAt = time.Now().UTC().Add(time.Hour)
	if _, execute, err := store.Begin(context.Background(), input); err != nil || !execute {
		t.Fatalf("expired non-recoverable reservation did not retain TTL behavior: execute=%v err=%v", execute, err)
	}
}

func TestRecoverableRoutesAreExactClosedBusinessCommands(t *testing.T) {
	want := []string{
		"POST /api/v1/exam-sessions",
		"POST /api/v1/exams/{examId}/capture-batches",
		"POST /api/v1/exams/{examId}/scoring-runs",
		"POST /api/v1/subjective-grading-batches",
		"POST /api/v1/subjective-grading-batches/{batchId}/enqueue",
		"POST /api/v1/review-tasks/{id}/submit",
		"POST /api/v1/arbitration-tasks/{id}/submit",
		"POST /api/v1/exams/{examId}/confirm-grades",
		"POST /api/v1/exams/{examId}/publish",
		"POST /api/v1/exams/{examId}/reports/export",
	}
	if len(recoverableRoutes) != len(want) {
		t.Fatalf("recoverable route allowlist changed without an explicit closed-command review: got=%d want=%d", len(recoverableRoutes), len(want))
	}
	for _, route := range want {
		if !recoverableRoutes[route] {
			t.Fatalf("closed business command missing from stale takeover allowlist: %s", route)
		}
	}
}

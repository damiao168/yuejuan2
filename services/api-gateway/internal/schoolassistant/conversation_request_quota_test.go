package schoolassistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type conversationQuotaFunc func(context.Context, string, int64) (bool, error)

func (f conversationQuotaFunc) Acquire(ctx context.Context, tenantID string, limit int64) (bool, error) {
	return f(ctx, tenantID, limit)
}

func TestConversationModelQuotaPreservesHTTPAndSSEBoundary(t *testing.T) {
	const limit = int64(10)
	for _, test := range []struct {
		name        string
		allowCount  int
		err         error
		disabled    bool
		public      bool
		status      int
		code        string
		usagePhases []string
	}{
		{name: "first capability denied", status: http.StatusTooManyRequests, code: conversationQuotaExceeded},
		{name: "first public stream denied", public: true, status: http.StatusTooManyRequests, code: conversationQuotaExceeded},
		{name: "first admission unavailable", err: errors.New("private-redis-detail"), status: http.StatusServiceUnavailable, code: conversationQuotaUnavailable},
		{name: "planning denied after capability", allowCount: 1, status: http.StatusOK, code: conversationQuotaExceeded, usagePhases: []string{"tool_capability"}},
		{name: "streaming answer denied after planning", allowCount: 2, status: http.StatusOK, code: conversationQuotaExceeded, usagePhases: []string{"tool_capability", "planning"}},
		{name: "later admission unavailable", allowCount: 1, err: errors.New("private-redis-detail"), status: http.StatusOK, code: conversationQuotaUnavailable, usagePhases: []string{"tool_capability"}},
		{name: "all three calls admitted", allowCount: 3, status: http.StatusOK, usagePhases: []string{"tool_capability", "planning", "answer"}},
		{name: "disabled quota never consulted", disabled: true, status: http.StatusOK, usagePhases: []string{"tool_capability", "planning", "answer"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			model := &conversationScriptModel{}
			usage := &conversationUsage{}
			response := httptest.NewRecorder()
			quotaCalls := 0
			quota := conversationQuotaFunc(func(_ context.Context, tenantID string, gotLimit int64) (bool, error) {
				quotaCalls++
				if tenantID != toolTestTenant || gotLimit != limit {
					t.Fatalf("incorrect quota boundary: tenant=%q limit=%d", tenantID, gotLimit)
				}
				if response.Flushed != (quotaCalls > 1) {
					t.Fatalf("incorrect SSE state at admission %d: flushed=%v", quotaCalls, response.Flushed)
				}
				if quotaCalls <= test.allowCount {
					return true, nil
				}
				return false, test.err
			})
			deps := ConversationDependencies{Models: conversationStore(), Model: model, Usage: usage, RequestQuota: quota, RequestsPerMinute: limit}
			if test.disabled {
				deps.RequestsPerMinute = 0
			}
			handler := NewHandler(Dependencies{Exams: &toolTestExams{}, Conversation: deps})
			request := conversationQuotaTestRequest(t, test.public)
			handler.ConversationStream(response, request)

			wantCalls := test.allowCount
			if test.code != "" {
				wantCalls++
			}
			if quotaCalls != wantCalls || model.probeCalls+len(model.requests)+model.streamCalls != len(test.usagePhases) {
				t.Fatalf("wrong dispatch count: quota=%d probe=%d plan=%d stream=%d", quotaCalls, model.probeCalls, len(model.requests), model.streamCalls)
			}
			assertConversationQuotaResponse(t, response, test.status, test.code)
			if len(usage.events) != len(test.usagePhases) {
				t.Fatalf("rejected or admitted dispatch was accounted incorrectly: %+v", usage.events)
			}
			for i, phase := range test.usagePhases {
				if event := usage.events[i]; event.Metadata["phase"] != phase || event.Status != "succeeded" || event.TenantID != toolTestTenant {
					t.Fatalf("wrong usage at step %d: %+v", i+1, event)
				}
			}
		})
	}
}

func conversationQuotaTestRequest(t *testing.T, public bool) *http.Request {
	t.Helper()
	input := conversationInput("拟一份简短的学校通知")
	input.WebSearch = public
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewRequest(http.MethodPost, "/api/v1/school-assistant/conversations/stream", bytes.NewReader(body)).WithContext(toolTestContext(t, "school_admin", "exam:manage"))
}

func assertConversationQuotaResponse(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	body := response.Body.String()
	isStream := strings.HasPrefix(response.Header().Get("Content-Type"), "text/event-stream")
	if response.Code != status || isStream != (status == http.StatusOK) || strings.Contains(body, "private-redis-detail") {
		t.Fatalf("wrong response status or transport: %d %s", response.Code, body)
	}
	if !isStream {
		if response.Flushed || strings.Contains(body, "event:") || !strings.Contains(body, `"code":"`+code+`"`) {
			t.Fatalf("first rejection committed SSE: %s", body)
		}
		return
	}
	var events []ConversationEvent
	for _, line := range strings.Split(body, "\n") {
		if payload, ok := strings.CutPrefix(line, "data: "); ok {
			var event ConversationEvent
			if err := json.Unmarshal([]byte(payload), &event); err != nil {
				t.Fatal(err)
			}
			events = append(events, event)
		}
	}
	if len(events) < 3 || events[0].Type != "model" || events[1].Type != "context" {
		t.Fatalf("pending model and estimate frames were not preserved: %s", body)
	}
	for i, event := range events {
		if event.Seq != i+1 || event.RequestID != events[0].RequestID {
			t.Fatalf("invalid SSE order: %s", body)
		}
	}
	last := events[len(events)-1]
	if code == "" && last.Type != "done" || code != "" && (last.Type != "error" || last.Code != code) {
		t.Fatalf("wrong terminal frame: %s", body)
	}
}

type conversationQuotaBrokenFlush struct{ *httptest.ResponseRecorder }

func (conversationQuotaBrokenFlush) FlushError() error { return errors.New("synthetic flush fault") }

func TestConversationModelQuotaTransportFailureStopsDispatch(t *testing.T) {
	model := &conversationScriptModel{}
	usage := &conversationUsage{}
	quotaCalls := 0
	quota := conversationQuotaFunc(func(context.Context, string, int64) (bool, error) {
		quotaCalls++
		return true, nil
	})
	handler := NewHandler(Dependencies{Conversation: ConversationDependencies{Models: conversationStore(), Model: model, Usage: usage, RequestQuota: quota, RequestsPerMinute: 1}})
	response := conversationQuotaBrokenFlush{httptest.NewRecorder()}
	handler.ConversationStream(response, conversationQuotaTestRequest(t, false))
	if quotaCalls != 1 || len(model.requests) != 0 || model.probeCalls != 0 || model.streamCalls != 0 || len(usage.events) != 0 || response.Body.Len() != 0 {
		t.Fatalf("broken SSE started model dispatch or wrote a second response: %+v, %+v, %s", model, usage.events, response.Body.String())
	}
}

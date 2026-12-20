package modelgovernance

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/modelprovider"
	"github.com/google/uuid"
)

type managedChatQuotaFunc func(context.Context, string, int64) (bool, error)

func (f managedChatQuotaFunc) Acquire(ctx context.Context, tenantID string, limit int64) (bool, error) {
	return f(ctx, tenantID, limit)
}

func newManagedQuotaConfig(t *testing.T, store *recordingUsageStore, tenant string) {
	t.Helper()
	verified := managedTextProbeFixture(successfulManagedProbe())
	_, err := store.CreateManagedAPIConfig(t.Context(), tenant, "synthetic-configurer", ManagedAPIConfigInput{
		ProviderKey: "custom", DisplayName: "synthetic chat", AdapterType: "openai_compatible",
		BaseURL: "https://chat-quota.invalid/v1", APIKey: "synthetic-quota-key-at-least-16",
		ModelName: "synthetic-chat", ModelVersion: "v1", Region: "global", Status: "active", IsDefault: true, InitialProbe: &verified,
	})
	if err != nil {
		t.Fatal(err)
	}
}

func managedQuotaRequest(t *testing.T, h *Handler, tenant, user string, stream bool) (*http.Request, http.HandlerFunc) {
	t.Helper()
	path := "/api/v1/ai-chat/completions"
	handler := h.CreateManagedChatCompletion
	if stream {
		path += "/stream"
		handler = h.StreamManagedChatCompletion
	}
	ctx := auth.WithUser(t.Context(), auth.User{ID: user, TenantID: tenant, Roles: []string{"school_admin"}})
	return httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(`{"messages":[{"role":"user","content":"synthetic chat"}]}`)), handler
}

func TestManagedChatQuotaRejectsNativeDispatchBeforeResponseStarts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		code   string
		err    error
	}{
		{"quota exceeded", http.StatusTooManyRequests, "model_quota_exceeded", nil},
		{"quota unavailable", http.StatusServiceUnavailable, "model_quota_unavailable", errors.New("private backend diagnostic")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newRecordingUsageStore()
			tenant := uuid.NewString()
			newManagedQuotaConfig(t, store, tenant)
			for _, stream := range []bool{false, true} {
				response := httptest.NewRecorder()
				checks := 0
				quota := managedChatQuotaFunc(func(_ context.Context, gotTenant string, limit int64) (bool, error) {
					if gotTenant != tenant || limit != 3 || response.Flushed {
						t.Fatalf("incorrect quota boundary at native admission: tenant=%q limit=%d flushed=%t", gotTenant, limit, response.Flushed)
					}
					checks++
					return false, tc.err
				})
				h := NewHandler(store, nil, nil).WithManagedChatRequestQuota(quota, 3).
					WithManagedAPIChatter(NewHTTPManagedAPIChatter(time.Second))
				request, handler := managedQuotaRequest(t, h, tenant, "synthetic-user", stream)
				handler(response, request)
				if checks != 1 || response.Code != tc.status || response.Header().Get(httpx.ErrorCodeHeader) != tc.code ||
					response.Flushed || !strings.HasPrefix(response.Header().Get("Content-Type"), "application/json") ||
					strings.Contains(response.Body.String(), "private backend diagnostic") || len(store.recorded()) != 0 {
					t.Fatalf("quota refusal changed wire or usage: stream=%t checks=%d status=%d body=%s events=%v", stream, checks, response.Code, response.Body, store.recorded())
				}
			}
		})
	}
}

func TestManagedChatQuotaSharesTenantAcrossAccountsAndModes(t *testing.T) {
	store := newRecordingUsageStore()
	tenant, other := uuid.NewString(), uuid.NewString()
	newManagedQuotaConfig(t, store, tenant)
	newManagedQuotaConfig(t, store, other)
	counts := map[string]int64{}
	quota := managedChatQuotaFunc(func(_ context.Context, tenantID string, limit int64) (bool, error) {
		counts[tenantID]++
		return counts[tenantID] <= limit, nil
	})
	chatter := &adversarialCountingChat{}
	h := NewHandler(store, nil, nil).WithManagedAPIChatter(chatter).WithManagedChatRequestQuota(quota, 1)
	for _, tc := range []struct {
		tenant, actor string
		stream        bool
		status        int
	}{
		{tenant, "first-account", false, http.StatusOK},
		{tenant, "second-account", true, http.StatusTooManyRequests},
		{other, "third-account", true, http.StatusOK},
	} {
		request, handler := managedQuotaRequest(t, h, tc.tenant, tc.actor, tc.stream)
		response := httptest.NewRecorder()
		handler(response, request)
		if response.Code != tc.status || tc.stream && tc.status == http.StatusOK && (!response.Flushed || !strings.Contains(response.Body.String(), `"type":"done"`)) {
			t.Fatalf("incorrect chat admission: %d %s", response.Code, response.Body)
		}
	}
	events := store.recorded()
	if counts[tenant] != 2 || counts[other] != 1 || chatter.calls != 2 || len(events) != 2 || events[0].TenantID != tenant || events[1].TenantID != other {
		t.Fatalf("quota does not follow authenticated tenant and actual dispatch: checks=%v calls=%d events=%v", counts, chatter.calls, events)
	}
}

func TestManagedChatQuotaRunsAtTransportAndStaysOutOfProbePath(t *testing.T) {
	checks, requests := 0, 0
	quota := managedChatRequestQuota{limit: 5, limiter: managedChatQuotaFunc(func(context.Context, string, int64) (bool, error) {
		checks++
		return true, nil
	})}
	ctx, err := quota.dispatchContext(t.Context(), uuid.NewString(), NewHTTPManagedAPIChatter(0), nil)
	if err != nil || checks != 0 {
		t.Fatalf("chat consumed quota before provider admission: checks=%d err=%v", checks, err)
	}
	config := ManagedAPIConfig{ProviderKey: "custom", BaseURL: "https://quota-boundary.invalid/v1", ModelName: uuid.NewString()}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, config.BaseURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: managedProbeRoundTripper(func(*http.Request) (*http.Response, error) {
		requests++
		return &http.Response{StatusCode: http.StatusTooManyRequests, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	call := func(send func(*http.Client, *http.Request, ManagedAPIConfig) (*http.Response, error), wantChecks int) {
		t.Helper()
		response, err := send(client, request.Clone(ctx), config)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusTooManyRequests || checks != wantChecks {
			t.Fatalf("transport status or quota classification changed: status=%d checks=%d", response.StatusCode, checks)
		}
	}
	call(doManagedChatGeneration, 1)
	// 探测与聊天共用熔断，探测入口不执行聊天准入。冷却期间聊天也不占租户额度。
	call(doManagedGeneration, 1)
	call(doManagedGeneration, 1)
	if _, err := doManagedChatGeneration(client, request, config); !errors.Is(err, modelprovider.ErrCircuitOpen) || checks != 1 || requests != 3 {
		t.Fatalf("open circuit paid for another call: err=%v checks=%d requests=%d", err, checks, requests)
	}
}

func TestManagedChatQuotaRejectsNativeDashScopeBeforeNetwork(t *testing.T) {
	checks := 0
	quota := managedChatRequestQuota{limit: 1, limiter: managedChatQuotaFunc(func(context.Context, string, int64) (bool, error) {
		checks++
		return false, nil
	})}
	chatter := NewHTTPManagedAPIChatter(time.Second)
	ctx, err := quota.dispatchContext(t.Context(), uuid.NewString(), chatter, nil)
	if err != nil {
		t.Fatal(err)
	}
	connection := ManagedAPIConnection{Config: ManagedAPIConfig{ProviderKey: "aliyun", BaseURL: "https://chat-quota.invalid/v1", ModelName: "qwen-quota", AdapterType: "dashscope_native"}}
	messages := []ManagedChatMessage{{Role: "user", Content: "synthetic chat"}}
	if _, err := chatter.Chat(ctx, connection, messages); !errors.Is(err, errManagedChatQuotaExceeded) {
		t.Fatalf("native DashScope chat was not rejected: %v", err)
	}
	if err := chatter.StreamChat(ctx, connection, messages, func(ManagedChatEvent) error { t.Fatal("denied dispatch emitted a frame"); return nil }); !errors.Is(err, errManagedChatQuotaExceeded) || checks != 2 {
		t.Fatalf("native DashScope stream was not rejected: checks=%d err=%v", checks, err)
	}
}

type managedChatQuotaBrokenFlush struct{ *httptest.ResponseRecorder }

func (managedChatQuotaBrokenFlush) FlushError() error { return errors.New("synthetic flush error") }

func TestManagedChatQuotaStopsDispatchWhenSSEFlushFails(t *testing.T) {
	store := newRecordingUsageStore()
	tenant := uuid.NewString()
	newManagedQuotaConfig(t, store, tenant)
	checks := 0
	quota := managedChatQuotaFunc(func(context.Context, string, int64) (bool, error) {
		checks++
		return true, nil
	})
	chatter := &adversarialCountingChat{}
	h := NewHandler(store, nil, nil).WithManagedAPIChatter(chatter).WithManagedChatRequestQuota(quota, 1)
	request, handler := managedQuotaRequest(t, h, tenant, "synthetic-user", true)
	response := managedChatQuotaBrokenFlush{httptest.NewRecorder()}
	handler(response, request)
	if checks != 1 || chatter.calls != 0 || response.Body.Len() != 0 || len(store.recorded()) != 0 {
		t.Fatalf("failed SSE startup reached the provider or wrote a second response: checks=%d calls=%d body=%s events=%v", checks, chatter.calls, response.Body, store.recorded())
	}
}

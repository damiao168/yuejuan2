package modelgovernance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/deps"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type waitingManagedChat struct {
	started chan<- struct{}
	finish  <-chan struct{}
}

func (c waitingManagedChat) Chat(ctx context.Context, _ ManagedAPIConnection, _ []ManagedChatMessage) (ManagedChatCompletion, error) {
	c.started <- struct{}{}
	select {
	case <-ctx.Done():
		return ManagedChatCompletion{}, ctx.Err()
	case <-c.finish:
		return ManagedChatCompletion{
			Message:      ManagedChatMessage{Role: "assistant", Content: "复习计划"},
			FinishReason: "stop",
		}, nil
	}
}

func (c waitingManagedChat) StreamChat(ctx context.Context, connection ManagedAPIConnection, messages []ManagedChatMessage, emit func(ManagedChatEvent) error) error {
	completion, err := c.Chat(ctx, connection, messages)
	if err != nil {
		return err
	}
	return emit(ManagedChatEvent{Type: "done", Completion: &completion})
}

func TestRedisManagedChatConcurrencyAcrossHandlers(t *testing.T) {
	address := strings.TrimSpace(os.Getenv("EDUGRADE_REDIS_TEST_ADDRESS"))
	if address == "" {
		t.Skip("EDUGRADE_REDIS_TEST_ADDRESS is required for the shared managed chat concurrency test")
	}
	redisConfig := config.RedisConfig{
		Addr: address, Username: os.Getenv("EDUGRADE_REDIS_TEST_USERNAME"), Password: os.Getenv("EDUGRADE_REDIS_TEST_PASSWORD"),
	}
	open := func() *redis.Client {
		t.Helper()
		client, err := deps.NewRedisRequestLimiterClient(redisConfig)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Close() })
		return client
	}
	clients := [2]*redis.Client{open(), open()}
	limiters := [2]deps.ScopedRequestLimiter{NewRedisManagedChatLimiter(clients[0]), NewRedisManagedChatLimiter(clients[1])}
	user := auth.User{ID: uuid.NewString(), TenantID: uuid.NewString(), Roles: []string{"school_admin"}}
	key := deps.ScopedRequestLimitKey(managedChatLimitPrefix, user.TenantID, user.ID)
	t.Cleanup(func() { _ = clients[0].Del(context.Background(), key).Err() })
	store := NewMemoryStore()
	verified := managedTextProbeFixture(successfulManagedProbe())
	_, err := store.CreateManagedAPIConfig(t.Context(), user.TenantID, user.ID, ManagedAPIConfigInput{
		ProviderKey: "deepseek", DisplayName: "DeepSeek", AdapterType: "openai_compatible",
		BaseURL: "https://api.deepseek.com", APIKey: "synthetic-key-at-least-16",
		ModelName: "deepseek-chat", ModelVersion: "deepseek-chat", Region: "global",
		Status: "active", IsDefault: true, InitialProbe: &verified,
	})
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, managedChatLimit+1)
	finish := make(chan struct{}, 1)
	chatter := waitingManagedChat{started: started, finish: finish}
	handlers := [2]*Handler{}
	for index, limiter := range limiters {
		handlers[index] = NewHandler(store, nil, nil).WithManagedAPIChatter(chatter).WithManagedChatLimiter(limiter)
	}
	call := func(ctx context.Context, handler *Handler, stream bool) *httptest.ResponseRecorder {
		path, serve := "/api/v1/ai-chat/completions", handler.CreateManagedChatCompletion
		if stream {
			path, serve = "/api/v1/ai-chat/completions/stream", handler.StreamManagedChatCompletion
		}
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"messages":[{"role":"user","content":"复习计划"}]}`))
		serve(response, request.WithContext(auth.WithUser(ctx, user)))
		return response
	}
	type admission struct {
		index    int
		response *httptest.ResponseRecorder
	}
	begin := make(chan struct{})
	cancels := [managedChatLimit + 1]context.CancelFunc{}
	results := make(chan admission, len(cancels))
	waitResult := func() admission {
		t.Helper()
		select {
		case result := <-results:
			return result
		case <-time.After(5 * time.Second):
			t.Fatal("managed chat request did not return")
			return admission{}
		}
	}
	waitModel := func() {
		t.Helper()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("admitted managed chat did not reach the model")
		}
	}
	assertCount := func(want int64) {
		t.Helper()
		got, err := clients[0].ZCard(t.Context(), key).Result()
		if err != nil || got != want {
			t.Fatalf("Redis reservations = %d, want %d, err=%v", got, want, err)
		}
	}

	// 同步和流式请求同时进两个处理器。模型阻塞期间，只有超过共享额度的请求先返回。
	for index := range cancels {
		ctx, cancel := context.WithCancel(t.Context())
		cancels[index] = cancel
		t.Cleanup(cancel)
		go func() {
			<-begin
			results <- admission{index, call(ctx, handlers[index%len(handlers)], index/len(handlers)%2 == 0)}
		}()
	}
	close(begin)
	denied := waitResult()
	if denied.response.Code != http.StatusTooManyRequests || !strings.Contains(denied.response.Body.String(), "ai_chat_concurrency_limit") {
		t.Fatalf("sixth managed chat: %d %s", denied.response.Code, denied.response.Body.String())
	}
	for range managedChatLimit {
		waitModel()
	}
	assertCount(managedChatLimit)
	if ttl, err := clients[0].PTTL(t.Context(), key).Result(); err != nil || ttl <= managedChatRequestTimeout || ttl > managedChatLeaseTTL {
		t.Fatalf("managed chat lease does not cover the request: %v %v", ttl, err)
	}
	for _, identity := range [][2]string{{uuid.NewString(), user.ID}, {user.TenantID, uuid.NewString()}} {
		release, allowed, err := limiters[1].Acquire(t.Context(), identity[0], identity[1])
		if err != nil || !allowed {
			t.Fatalf("different tenant or account shared the limit: allowed=%t, err=%v", allowed, err)
		}
		release()
	}

	// 另一实例在四条旧请求继续占位时补入，在正常完成后再次释放名额。
	cancelIndex := (denied.index + 1) % len(cancels)
	cancels[cancelIndex]()
	if canceled := waitResult(); canceled.index != cancelIndex {
		t.Fatalf("request %d returned after canceling request %d", canceled.index, cancelIndex)
	}
	assertCount(managedChatLimit - 1)
	go func() {
		results <- admission{len(cancels), call(t.Context(), handlers[(cancelIndex+1)%len(handlers)], true)}
	}()
	waitModel()
	assertCount(managedChatLimit)
	for _, cancel := range cancels {
		cancel()
	}
	for range managedChatLimit - 1 {
		waitResult()
	}
	assertCount(1)
	finish <- struct{}{}
	completed := waitResult()
	if completed.index != len(cancels) || completed.response.Code != http.StatusOK || !strings.Contains(completed.response.Body.String(), `"type":"done"`) {
		t.Fatalf("replacement managed chat did not complete SSE: %d %s", completed.response.Code, completed.response.Body.String())
	}
	assertCount(0)

	if err := clients[1].Close(); err != nil {
		t.Fatal(err)
	}
	for _, stream := range []bool{false, true} {
		unavailable := call(t.Context(), handlers[1], stream)
		if unavailable.Code != http.StatusServiceUnavailable || !strings.Contains(unavailable.Body.String(), "ai_chat_limiter_unavailable") {
			t.Fatalf("Redis failure did not refuse stream=%t: %d %s", stream, unavailable.Code, unavailable.Body.String())
		}
	}
}

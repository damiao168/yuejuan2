package schoolassistant

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/deps"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestConversationMemoryLimiterReleaseIsIdempotent(t *testing.T) {
	limiter := newMemoryConversationLimiter()
	acquire := func() func() {
		t.Helper()
		release, ok, err := limiter.Acquire(t.Context(), "tenant", "actor")
		if err != nil || !ok {
			t.Fatalf("acquire allowed=%v err=%v", ok, err)
		}
		return release
	}
	first := acquire()
	first()
	for range conversationLimit {
		defer acquire()()
	}
	first()
	if _, ok, err := limiter.Acquire(t.Context(), "tenant", "actor"); err != nil || ok {
		t.Fatalf("duplicate release affected a new slot: allowed=%v err=%v", ok, err)
	}
}

type conversationBlockingModel struct {
	started chan struct{}
	finish  <-chan error
}

func (m conversationBlockingModel) Complete(ctx context.Context, _ modelgovernance.ManagedAPIConnection, _ modelgovernance.AgentRequest) (modelgovernance.AgentResponse, error) {
	m.started <- struct{}{}
	select {
	case <-ctx.Done():
		return modelgovernance.AgentResponse{}, ctx.Err()
	case err := <-m.finish:
		return modelgovernance.AgentResponse{Message: modelgovernance.AgentMessage{Role: "assistant", Content: "请按时参加考试。"}, FinishReason: "stop"}, err
	}
}

func TestRedisSchoolAssistantConversationLimitAcrossHandlers(t *testing.T) {
	address := strings.TrimSpace(os.Getenv("EDUGRADE_REDIS_TEST_ADDRESS"))
	if address == "" {
		t.Skip("EDUGRADE_REDIS_TEST_ADDRESS is required for the shared school assistant concurrency test")
	}
	cfg := config.RedisConfig{Addr: address, Username: os.Getenv("EDUGRADE_REDIS_TEST_USERNAME"), Password: os.Getenv("EDUGRADE_REDIS_TEST_PASSWORD")}
	open := func() *redis.Client {
		t.Helper()
		c, err := deps.NewRedisRequestLimiterClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	clients := []*redis.Client{open(), open()}
	limiters := []ConversationLimiter{NewRedisConversationLimiter(clients[0]), NewRedisConversationLimiter(clients[1])}
	principalCtx := toolTestContext(t, "school_admin")
	user, scope, err := principal(principalCtx)
	if err != nil {
		t.Fatal(err)
	}
	// 每轮只操作随机账号的键。两套处理器以相同认证租户和账号争用额度。
	user.ID = uuid.NewString()
	scope.ActorID = user.ID
	principalCtx = auth.WithAccessScope(auth.WithUser(t.Context(), user), scope)
	key := deps.ScopedRequestLimitKey(conversationPrefix, user.TenantID, user.ID)
	t.Cleanup(func() { _ = clients[0].Del(context.Background(), key).Err() })
	started := make(chan struct{}, conversationLimit+1)
	finish := make(chan error)
	model := conversationBlockingModel{started: started, finish: finish}
	handlers := make([]*Handler, len(limiters))
	for i, limiter := range limiters {
		handlers[i] = NewHandler(Dependencies{Conversation: ConversationDependencies{
			Models: conversationStore(), Model: model, Limiter: limiter, DirectAnswerEnabled: true,
		}})
	}
	call := func(ctx context.Context, handler *Handler, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/school-assistant/conversations/stream", strings.NewReader(body)).WithContext(ctx)
		response := httptest.NewRecorder()
		handler.ConversationStream(response, request)
		return response
	}
	const body = `{"messages":[{"role":"user","content":"起草考试通知"}]}`
	waitStarted := func() {
		t.Helper()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("admitted conversation did not reach the model")
		}
	}
	waitResponse := func(done <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		t.Helper()
		select {
		case got := <-done:
			return got
		case <-time.After(5 * time.Second):
			t.Fatal("conversation did not finish and release its slot")
			return nil
		}
	}
	assertCount := func(want int64) {
		t.Helper()
		got, err := clients[0].ZCard(t.Context(), key).Result()
		if err != nil || got != want {
			t.Fatalf("Redis reservations = %d, want %d, err=%v", got, want, err)
		}
	}
	start := func(handler *Handler) (context.CancelFunc, <-chan *httptest.ResponseRecorder) {
		ctx, cancel := context.WithCancel(principalCtx)
		t.Cleanup(cancel)
		result := make(chan *httptest.ResponseRecorder, 1)
		go func() { result <- call(ctx, handler, body) }()
		waitStarted()
		return cancel, result
	}
	type admissionResponse struct {
		index    int
		response *httptest.ResponseRecorder
	}
	begin := make(chan struct{})
	cancels := make([]context.CancelFunc, conversationLimit+1)
	responses := make(chan admissionResponse, len(cancels))
	waitAdmission := func() admissionResponse {
		t.Helper()
		select {
		case result := <-responses:
			return result
		case <-time.After(5 * time.Second):
			t.Fatal("expected one of the competing requests to finish")
			return admissionResponse{}
		}
	}
	// 六条请求一起竞争。获准的请求停在模型调用，先返回的只能是第六条拒绝。
	for i := range cancels {
		ctx, cancel := context.WithCancel(principalCtx)
		cancels[i] = cancel
		t.Cleanup(cancel)
		go func() {
			<-begin
			responses <- admissionResponse{i, call(ctx, handlers[i%len(handlers)], body)}
		}()
	}
	close(begin)
	denied := waitAdmission()
	if denied.response.Code != http.StatusTooManyRequests || !strings.Contains(denied.response.Body.String(), "ai_chat_concurrency_limit") {
		t.Fatalf("sixth request: %d %s", denied.response.Code, denied.response.Body.String())
	}
	for range conversationLimit {
		waitStarted()
	}
	assertCount(conversationLimit)
	expiry, err := clients[0].PExpireTime(t.Context(), key).Result()
	if err != nil || expiry <= 0 {
		t.Fatalf("active key must expire: %v %v", expiry, err)
	}
	if ttl, err := clients[0].PTTL(t.Context(), key).Result(); err != nil || ttl <= conversationLeaseTTL-10*time.Second || ttl > conversationLeaseTTL {
		t.Fatalf("active key TTL: %v %v", ttl, err)
	}
	if retry := call(principalCtx, handlers[1], body); retry.Code != http.StatusTooManyRequests {
		t.Fatalf("retry while full: %d %s", retry.Code, retry.Body.String())
	}
	if after, err := clients[0].PExpireTime(t.Context(), key).Result(); err != nil || after != expiry {
		t.Fatalf("denial changed expiry: %v %v", after, err)
	}
	for _, ids := range [][2]string{{uuid.NewString(), user.ID}, {user.TenantID, uuid.NewString()}} {
		release, ok, err := limiters[1].Acquire(t.Context(), ids[0], ids[1])
		if err != nil || !ok {
			t.Fatalf("other tenant or actor shared the limit: %t %v", ok, err)
		}
		release()
	}

	// 持满时只取消一条，在另一实例立即补入。释放不依赖已取消的请求上下文。
	admittedIndex := (denied.index + 1) % len(cancels)
	cancels[admittedIndex]()
	if canceled := waitAdmission(); canceled.index != admittedIndex {
		t.Fatalf("request %d returned after canceling request %d", canceled.index, admittedIndex)
	}
	assertCount(conversationLimit - 1)
	replacementCancel, replacementResult := start(handlers[(admittedIndex+1)%len(handlers)])
	assertCount(conversationLimit)
	replacementCancel()
	waitResponse(replacementResult)
	for _, cancel := range cancels {
		cancel()
	}
	for range conversationLimit - 1 {
		waitAdmission()
	}
	assertCount(0)

	invalid := call(principalCtx, handlers[0], `{"messages":[{"role":"system","content":"invalid"}]}`)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid prepared request: %d %s", invalid.Code, invalid.Body.String())
	}
	assertCount(0)
	_, result := start(handlers[0])
	finish <- errors.New("synthetic provider failure")
	if got := waitResponse(result); !strings.Contains(got.Body.String(), "ai_chat_provider_failed") {
		t.Fatalf("provider failure did not reach SSE: %d %s", got.Code, got.Body.String())
	}
	assertCount(0)
	_, result = start(handlers[1])
	finish <- nil
	if got := waitResponse(result); !strings.Contains(got.Body.String(), `"type":"done"`) {
		t.Fatalf("successful conversation did not finish SSE: %d %s", got.Code, got.Body.String())
	}
	assertCount(0)

	// 模拟网关退出时遗留的已过期令牌，另一实例回收后旧释放不能影响新的占位。
	oldRelease, ok, err := limiters[0].Acquire(t.Context(), user.TenantID, user.ID)
	if err != nil || !ok {
		t.Fatalf("original slot: %t %v", ok, err)
	}
	tokens, err := clients[0].ZRange(t.Context(), key, 0, -1).Result()
	if err != nil || len(tokens) != 1 {
		t.Fatalf("original token count=%d err=%v", len(tokens), err)
	}
	if err := clients[0].ZAdd(t.Context(), key, redis.Z{Score: 1, Member: tokens[0]}).Err(); err != nil {
		t.Fatal(err)
	}
	newRelease, ok, err := limiters[1].Acquire(t.Context(), user.TenantID, user.ID)
	if err != nil || !ok {
		t.Fatalf("replacement slot: %t %v", ok, err)
	}
	oldRelease()
	oldRelease()
	assertCount(1)
	newRelease()
	assertCount(0)

	if err := clients[1].Close(); err != nil {
		t.Fatal(err)
	}
	unavailable := call(principalCtx, handlers[1], body)
	if unavailable.Code != http.StatusServiceUnavailable || !strings.Contains(unavailable.Body.String(), "assistant_unavailable") {
		t.Fatalf("Redis failure must refuse new conversations: %d %s", unavailable.Code, unavailable.Body.String())
	}
}

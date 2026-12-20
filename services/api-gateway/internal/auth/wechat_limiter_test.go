package auth

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestWechatEntryLimiterReservesCreationQuotaAtomically(t *testing.T) {
	limiter := NewMemoryWechatEntryLimiter()
	now := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	var allowed atomic.Int32
	var workers sync.WaitGroup
	start := make(chan struct{})
	for range 32 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			if decision := limiter.Allow(t.Context(), wechatEntryChallenge, "203.0.113.1", now); decision.Allowed {
				allowed.Add(1)
			}
		}()
	}
	close(start)
	workers.Wait()
	if allowed.Load() != 15 {
		t.Fatalf("concurrent creation quota admitted %d requests, want 15", allowed.Load())
	}
	if decision := limiter.Allow(t.Context(), wechatEntryChallenge, "203.0.113.2", now); !decision.Allowed {
		t.Fatal("one source exhausted another source's quota")
	}
	if decision := limiter.Allow(t.Context(), wechatEntryChallenge, "203.0.113.1", now.Add(time.Minute)); !decision.Allowed {
		t.Fatal("creation quota did not expire at its original window boundary")
	}
}

// 同一学校出口有 30 个正常浏览器；1.8 秒的现有轮询节奏不能消耗二维码创建或密码失败额度。
func TestWechatEntryLimiterKeepsSharedNATPollingSeparateFromOtherEntries(t *testing.T) {
	limiter := NewMemoryWechatEntryLimiter()
	now := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	for range 15 {
		if decision := limiter.Allow(t.Context(), wechatEntryChallenge, "203.0.113.1", now); !decision.Allowed {
			t.Fatal("creation quota exhausted early")
		}
	}
	for offset := time.Duration(0); offset < time.Minute; offset += 1800 * time.Millisecond {
		for range 30 {
			if decision := limiter.Allow(t.Context(), wechatEntryPoll, "203.0.113.1", now.Add(offset)); !decision.Allowed {
				t.Fatal("normal shared-NAT polling was throttled")
			}
		}
	}
	if decision := limiter.Allow(t.Context(), wechatEntryCallback, "203.0.113.1", now); !decision.Allowed {
		t.Fatal("creation and polling consumed callback quota")
	}
	// 即使底层存储复用同一实例，入口键也不与密码账号键冲突。
	shared := NewLoginFailureLimiter(1, time.Minute)
	isolated := newWechatEntryLimiter(func(int) loginReservationLimiter { return shared })
	if decision := isolated.Allow(t.Context(), wechatEntryChallenge, "203.0.113.1", now); !decision.Allowed {
		t.Fatal("first challenge was blocked")
	}
	passwordGuard := NewLayeredLoginAttemptGuard(shared, nil, nil)
	if _, blocked := passwordGuard.Check(t.Context(), LoginAttempt{TenantCode: "demo", Identifier: "teacher", IPAddress: "203.0.113.1"}, now); blocked {
		t.Fatal("wechat request polluted password failure quota")
	}
}

func TestRedisWechatEntryQuotaIsSharedAcrossInstances(t *testing.T) {
	client, _ := loginReservationRedis(t)
	source, raw := isolatedRedisWechatSource(t, client)
	handlers := make([]*Handler, 2)
	for index := range handlers {
		handler, _ := wechatTestHandler(t)
		handler.wechatLimiter = NewRedisWechatEntryLimiter(client)
		handler.loginLimiterFailClosed = true
		handlers[index] = handler
	}
	var accepted, limited atomic.Int32
	var requests sync.WaitGroup
	start := make(chan struct{})
	for i := range 32 {
		requests.Go(func() {
			<-start
			request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/wechat/challenges", strings.NewReader(`{"tenant_code":"demo"}`))
			request.Header.Set("Content-Type", "application/json")
			request.RemoteAddr = net.JoinHostPort(source, "54321")
			response := httptest.NewRecorder()
			handlers[i%len(handlers)].StartWechatLogin(response, request)
			switch response.Code {
			case http.StatusCreated:
				accepted.Add(1)
			case http.StatusTooManyRequests:
				limited.Add(1)
				if response.Header().Get("Retry-After") == "" {
					t.Error("rate-limited request did not get Retry-After")
				}
			default:
				t.Errorf("request returned unexpected status %d", response.Code)
			}
		})
	}
	close(start)
	requests.Wait()
	if accepted.Load() != 15 || limited.Load() != 17 {
		t.Fatalf("concurrent requests got %d created and %d rate-limited, want 15 and 17", accepted.Load(), limited.Load())
	}
	key := (&RedisLoginFailureLimiter{}).redisKey(raw)
	if count, err := client.ZCard(t.Context(), key).Result(); err != nil || count != 15 {
		t.Fatalf("sliding window stored %d admissions, want 15: %v", count, err)
	}
	handler, memory := wechatTestHandler(t)
	store := &countedWechatEntryStore{MemoryStore: memory}
	handler.store = store
	handler.wechatLimiter = handlers[1].wechatLimiter
	handler.loginLimiterFailClosed = true
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/wechat/challenges", strings.NewReader(`{"tenant_code":"demo"}`))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = net.JoinHostPort(source, "54321")
	response := httptest.NewRecorder()
	handler.StartWechatLogin(response, request)
	if response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") == "" || store.writes != 0 {
		t.Fatalf("full distributed window reached storage: status=%d retry=%q writes=%d", response.Code, response.Header().Get("Retry-After"), store.writes)
	}
}

func TestRedisWechatSlidingWindowExpiresEachAdmissionAndIgnoresGatewayClock(t *testing.T) {
	client, _ := loginReservationRedis(t)
	source, raw := isolatedRedisWechatSource(t, client)
	key := (&RedisLoginFailureLimiter{}).redisKey(raw)
	now, err := client.Time(t.Context()).Result()
	if err != nil {
		t.Fatal(err)
	}
	members := []redis.Z{{Score: float64(now.Add(-61 * time.Second).UnixMilli()), Member: "expired"}}
	for index := range 14 {
		members = append(members, redis.Z{Score: float64(now.Add(-20 * time.Second).UnixMilli()), Member: fmt.Sprintf("current-%d", index)})
	}
	if err := client.ZAdd(t.Context(), key, members...).Err(); err != nil {
		t.Fatal(err)
	}
	limiter := NewRedisWechatEntryLimiter(client)
	if got := limiter.Allow(t.Context(), wechatEntryChallenge, source, now.Add(-time.Hour)); !got.Allowed || got.Degraded {
		t.Fatalf("expired entry still occupied one slot: %+v", got)
	}
	if got := limiter.Allow(t.Context(), wechatEntryChallenge, source, now.Add(time.Hour)); got.Allowed || got.Degraded || got.RetryAfter < 20*time.Second || got.RetryAfter > 40*time.Second {
		t.Fatalf("remaining admissions did not determine retry delay: %+v", got)
	}
	if _, err := client.ZScore(t.Context(), key, "expired").Result(); err != redis.Nil {
		t.Fatalf("expired entry survived cleanup: %v", err)
	}
}

func TestRedisWechatSlidingWindowPreservesLegacyActiveQuota(t *testing.T) {
	client, _ := loginReservationRedis(t)
	source, raw := isolatedRedisWechatSource(t, client)
	legacy := NewRedisLoginFailureLimiter(client, 15, time.Minute)
	for range 14 {
		if receipt, _, blocked := legacy.Reserve(t.Context(), raw, time.Now()); receipt.fallback || blocked {
			t.Fatal("could not create legacy reservations")
		}
	}
	limiter := NewRedisWechatEntryLimiter(client)
	if got := limiter.Allow(t.Context(), wechatEntryChallenge, source, time.Now()); !got.Allowed || got.Degraded {
		t.Fatalf("unused legacy quota should admit a request: %+v", got)
	}
	if got := limiter.Allow(t.Context(), wechatEntryChallenge, source, time.Now()); got.Allowed || got.Degraded || got.RetryAfter <= 0 {
		t.Fatalf("switch reset the active legacy quota: %+v", got)
	}
	requireRedisReservationCount(t, client, raw, 15)
}

func isolatedRedisWechatSource(t *testing.T, client *redis.Client) (string, string) {
	t.Helper()
	hex := strings.ReplaceAll(uuid.NewString(), "-", "")
	source := fmt.Sprintf("2001:db8:%s:%s:%s:%s:%s:%s", hex[:4], hex[4:8], hex[8:12], hex[12:16], hex[16:20], hex[20:24])
	raw := "wechat-entry|" + wechatEntryChallenge + "|" + normalizeLoginSource(source)
	cleanupLoginReservationRedisKey(t, client, raw)
	return source, raw
}

type countedWechatEntryStore struct {
	*MemoryStore
	reads, writes int
}

func (s *countedWechatEntryStore) CreateWechatLoginChallenge(ctx context.Context, input CreateWechatLoginChallengeInput) error {
	s.writes++
	return s.MemoryStore.CreateWechatLoginChallenge(ctx, input)
}

func (s *countedWechatEntryStore) FindWechatLoginChallenge(ctx context.Context, id, pollHash string, now time.Time) (WechatLoginChallenge, error) {
	s.reads++
	return s.MemoryStore.FindWechatLoginChallenge(ctx, id, pollHash, now)
}

func (s *countedWechatEntryStore) FindWechatLoginChallengeByState(ctx context.Context, stateHash string, now time.Time) (WechatLoginChallenge, error) {
	s.reads++
	return s.MemoryStore.FindWechatLoginChallengeByState(ctx, stateHash, now)
}

func TestWechatEntriesFailClosedBeforeStorageAndExchange(t *testing.T) {
	for _, test := range []struct {
		name, method, path, body string
		handle                   func(*Handler, http.ResponseWriter, *http.Request)
	}{
		{"challenge", http.MethodPost, "/auth/wechat/challenges", `{"tenant_code":"demo"}`, (*Handler).StartWechatLogin},
		{"poll", http.MethodPost, "/auth/wechat/session", `{"challenge_id":"challenge","poll_token":"poll"}`, (*Handler).PollWechatLogin},
		{"callback", http.MethodGet, "/auth/wechat/callback?state=state&code=code", "", (*Handler).WechatCallback},
	} {
		t.Run(test.name, func(t *testing.T) {
			handler, memory := wechatTestHandler(t)
			store := &countedWechatEntryStore{MemoryStore: memory}
			handler.store = store
			handler.wechatLimiter = NewRedisWechatEntryLimiter(nil)
			handler.loginLimiterFailClosed = true
			request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			test.handle(handler, response, request)
			if response.Code != http.StatusServiceUnavailable || store.reads != 0 || store.writes != 0 || len(response.Result().Cookies()) != 0 {
				t.Fatalf("degraded limiter reached authentication work: status=%d reads=%d writes=%d cookies=%v", response.Code, store.reads, store.writes, response.Result().Cookies())
			}
			if response.Header().Get("Cache-Control") != authNoStore {
				t.Fatal("denied authentication response must not be cached")
			}
		})
	}
}

func TestWechatCreationLimitRejectsBeforeChallengeWork(t *testing.T) {
	handler, memory := wechatTestHandler(t)
	store := &countedWechatEntryStore{MemoryStore: memory}
	handler.store = store
	request := httptest.NewRequest(http.MethodPost, "/auth/wechat/challenges", strings.NewReader(`{"tenant_code":"demo"}`))
	request.Header.Set("Content-Type", "application/json")
	for range 15 {
		handler.wechatLimiter.Allow(t.Context(), wechatEntryChallenge, handler.remoteIP(request), time.Now().UTC())
	}
	response := httptest.NewRecorder()
	handler.StartWechatLogin(response, request)
	if response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") == "" || store.writes != 0 {
		t.Fatalf("rate limit reached challenge creation: status=%d retry=%q writes=%d", response.Code, response.Header().Get("Retry-After"), store.writes)
	}
}

type recoveredWechatEntryLimiter struct{ limiter *wechatEntryLimiter }

func (l recoveredWechatEntryLimiter) Allow(ctx context.Context, entry, source string, now time.Time) WechatEntryDecision {
	decision := l.limiter.Allow(ctx, entry, source, now)
	// 固定在本次预占返回后恢复健康位，模拟其他请求或探测成功，不依赖协程调度碰巧触发窗口。
	for _, limiter := range l.limiter.entries {
		limiter.(*redisWechatEntryWindow).markHealthy()
	}
	return decision
}

func (l recoveredWechatEntryLimiter) Degraded() bool { return l.limiter.Degraded() }

func TestWechatEntriesKeepFailedReservationClosedAfterHealthRecovers(t *testing.T) {
	// 已关闭客户端立即走实际 Redis 错误与 fallback 路径；nil 客户端覆盖没有 receipt 的早退。
	closedClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0"})
	if err := closedClient.Close(); err != nil {
		t.Fatal(err)
	}
	for _, client := range []struct {
		name   string
		client redis.UniversalClient
	}{{"nil client", nil}, {"failed reservation", closedClient}} {
		for _, entry := range []struct {
			name, method, path, body string
			handle                   func(*Handler, http.ResponseWriter, *http.Request)
		}{
			{"challenge", http.MethodPost, "/auth/wechat/challenges", `{"tenant_code":"demo"}`, (*Handler).StartWechatLogin},
			{"poll", http.MethodPost, "/auth/wechat/session", `{"challenge_id":"challenge","poll_token":"poll"}`, (*Handler).PollWechatLogin},
			{"callback", http.MethodGet, "/auth/wechat/callback?state=state&code=code", "", (*Handler).WechatCallback},
		} {
			t.Run(client.name+"/"+entry.name, func(t *testing.T) {
				handler, memory := wechatTestHandler(t)
				store := &countedWechatEntryStore{MemoryStore: memory}
				handler.store = store
				limiter := NewRedisWechatEntryLimiter(client.client).(*wechatEntryLimiter)
				handler.wechatLimiter = recoveredWechatEntryLimiter{limiter: limiter}
				handler.loginLimiterFailClosed = true
				request := httptest.NewRequest(entry.method, entry.path, strings.NewReader(entry.body))
				request.Header.Set("Content-Type", "application/json")
				response := httptest.NewRecorder()
				entry.handle(handler, response, request)
				if limiter.Degraded() {
					t.Fatal("test did not restore the shared health state")
				}
				if response.Code != http.StatusServiceUnavailable || store.reads != 0 || store.writes != 0 || len(response.Result().Cookies()) != 0 {
					t.Fatalf("shared recovery allowed failed reservation into authentication: status=%d reads=%d writes=%d cookies=%v", response.Code, store.reads, store.writes, response.Result().Cookies())
				}
			})
		}
	}
}

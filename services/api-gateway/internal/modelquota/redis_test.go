package modelquota

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/deps"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestInvalidModelRequestQuotaNeverAdmits(t *testing.T) {
	limiter := NewRedisLimiter(nil)
	for _, tc := range []struct {
		tenant string
		limit  int64
	}{
		{"", 1},
		{uuid.Nil.String(), 1},
		{uuid.NewString(), 0},
		{uuid.NewString(), 1},
	} {
		if ok, err := limiter.Acquire(t.Context(), tc.tenant, tc.limit); ok || err == nil {
			t.Fatalf("invalid configuration or missing backend admitted a model request: ok=%t err=%v", ok, err)
		}
	}
}

func TestModelRequestQuotaKeepsFeatureKeysIndependent(t *testing.T) {
	tenant := uuid.New()
	assistant := NewRedisLimiter(nil)
	chat := NewManagedChatRedisLimiter(nil)
	if key := assistant.requestKey(tenant); key != "edugrade:model-quota:school-assistant:minute:"+tenant.String() {
		t.Fatalf("school assistant quota changed its deployed key: %s", key)
	}
	if key := chat.requestKey(tenant); key != "edugrade:model-quota:managed-chat:minute:"+tenant.String() {
		t.Fatalf("managed chat quota key overlaps another feature: %s", key)
	}
}

func TestRedisModelRequestQuotaSharesRollingWindowAcrossGateways(t *testing.T) {
	address := strings.TrimSpace(os.Getenv("EDUGRADE_REDIS_TEST_ADDRESS"))
	if address == "" {
		t.Skip("isolated Redis test endpoint required")
	}
	cfg := config.RedisConfig{Addr: address, Username: os.Getenv("EDUGRADE_REDIS_TEST_USERNAME"), Password: os.Getenv("EDUGRADE_REDIS_TEST_PASSWORD")}
	open := func() *redis.Client {
		t.Helper()
		client, err := deps.NewRedisRequestLimiterClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Close() })
		return client
	}
	clients := []*redis.Client{open(), open()}
	limiters := []*RedisLimiter{NewRedisLimiter(clients[0]), NewRedisLimiter(clients[1])}
	managedChat := NewManagedChatRedisLimiter(clients[1])
	tenant, another, broken := uuid.New(), uuid.New(), uuid.New()
	key := limiters[0].requestKey(tenant)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := clients[0].Del(ctx, key, limiters[0].requestKey(another), limiters[0].requestKey(broken), managedChat.requestKey(tenant)).Err(); err != nil {
			t.Errorf("remove private fixture keys: %v", err)
		}
	})

	const limit, attempts = 5, 16
	var allowed atomic.Int64
	var group sync.WaitGroup
	start := make(chan struct{})
	for index := range attempts {
		group.Go(func() {
			<-start
			ok, err := limiters[index%len(limiters)].Acquire(t.Context(), tenant.String(), limit)
			if err != nil {
				t.Errorf("cross-gateway quota: %v", err)
			}
			if ok {
				allowed.Add(1)
			}
		})
	}
	close(start)
	group.Wait()
	if got := allowed.Load(); got != limit {
		t.Fatalf("allowed %d paid calls, want %d", got, limit)
	}
	if ok, err := managedChat.Acquire(t.Context(), tenant.String(), 1); err != nil || !ok {
		t.Fatalf("school assistant consumed managed chat quota: ok=%t err=%v", ok, err)
	}
	if ok, err := managedChat.Acquire(t.Context(), tenant.String(), 1); err != nil || ok {
		t.Fatalf("second managed chat call escaped feature quota: ok=%t err=%v", ok, err)
	}

	if ok, err := limiters[0].Acquire(t.Context(), another.String(), 1); err != nil || !ok {
		t.Fatalf("other tenant consumed first tenant quota: ok=%t err=%v", ok, err)
	}
	if ttl, err := clients[0].PTTL(t.Context(), key).Result(); err != nil || ttl <= 0 || ttl > time.Minute {
		t.Fatalf("quota key has invalid lifetime: ttl=%v err=%v", ttl, err)
	}

	// 制造已移出滚动窗口的记录。用 Redis 时钟定位过期日，不等待墙钟经过一整分钟。
	now, err := clients[0].Time(t.Context()).Result()
	if err != nil {
		t.Fatal(err)
	}
	members, err := clients[0].ZRange(t.Context(), key, 0, -1).Result()
	if err != nil || len(members) != limit {
		t.Fatalf("stored %d reservations: %v", len(members), err)
	}
	for _, member := range members {
		if err := clients[0].ZAdd(t.Context(), key, redis.Z{Member: member, Score: float64(now.Add(-time.Minute).UnixMilli())}).Err(); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := limiters[1].Acquire(t.Context(), tenant.String(), limit); err != nil || !ok {
		t.Fatalf("expired requests still count against quota: ok=%t err=%v", ok, err)
	}
	if count, err := clients[0].ZCard(t.Context(), key).Result(); err != nil || count != 1 {
		t.Fatalf("quota window retained old requests: count=%d err=%v", count, err)
	}

	if err := clients[0].Set(t.Context(), limiters[0].requestKey(broken), "wrong-type", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	if ok, err := limiters[1].Acquire(t.Context(), broken.String(), 1); ok || err == nil {
		t.Fatalf("corrupt quota counter allows paid request: ok=%t err=%v", ok, err)
	}
}

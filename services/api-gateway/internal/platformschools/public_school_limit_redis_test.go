package platformschools

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type publicSchoolDeadlineScript struct {
	redis.Scripter
	deadline time.Time
}

func (s *publicSchoolDeadlineScript) EvalSha(ctx context.Context, _ string, _ []string, _ ...any) *redis.Cmd {
	s.deadline, _ = ctx.Deadline()
	result := redis.NewCmd(ctx)
	result.SetVal(int64(1))
	return result
}

func TestRedisPublicSchoolLookupCapsRequestDeadline(t *testing.T) {
	script := &publicSchoolDeadlineScript{}
	limiter := NewRedisPublicSchoolReadLimiter(script)
	begin := time.Now()
	if ok, err := limiter.Allow(context.Background(), "192.0.2.1"); !ok || err != nil {
		t.Fatalf("fixture reservation = %t, error %v", ok, err)
	}
	if script.deadline.Before(begin.Add(500*time.Millisecond)) || script.deadline.After(time.Now().Add(500*time.Millisecond)) {
		t.Fatalf("invalid request deadline %s", script.deadline)
	}
	deadline := time.Now().Add(50 * time.Millisecond)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	if ok, err := limiter.Allow(ctx, "192.0.2.1"); !ok || err != nil || !script.deadline.Equal(deadline) {
		t.Fatalf("earlier request deadline was not preserved: deadline=%s, result=%t, error=%v", script.deadline, ok, err)
	}
}

func TestRedisPublicSchoolLookupFixedWindowAndSourceCapacity(t *testing.T) {
	address := strings.TrimSpace(os.Getenv("EDUGRADE_REDIS_TEST_ADDRESS"))
	if address == "" {
		t.Skip("EDUGRADE_REDIS_TEST_ADDRESS is required for the real Redis window test")
	}
	client := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	ctx := t.Context()
	prefix := "edugrade:test:public-school:{" + uuid.NewString() + "}:"
	index, first, second, third := prefix+"sources", prefix+"first", prefix+"second", prefix+"third"
	t.Cleanup(func() {
		if err := client.Del(context.Background(), index, first, second, third).Err(); err != nil {
			t.Errorf("remove isolated school quota keys: %v", err)
		}
	})
	assertAllowed := func(counter string, want int) {
		t.Helper()
		got, err := redisPublicSchoolWindow.Run(ctx, client, []string{index, counter}, 2, publicSchoolReadWindow.Milliseconds(), 2).Int()
		if err != nil || got != want {
			t.Fatalf("window result = %d, want %d, error %v", got, want, err)
		}
	}
	assertAllowed(first, 1)
	expiry, err := client.PExpireTime(ctx, first).Result()
	if err != nil || expiry <= 0 {
		t.Fatalf("first window expiry = %s, error %v", expiry, err)
	}
	assertAllowed(first, 1)
	assertAllowed(first, 0)
	if got, err := client.PExpireTime(ctx, first).Result(); err != nil || got != expiry {
		t.Fatalf("changes to an active window moved expiry from %s to %s, error %v", expiry, got, err)
	}
	assertAllowed(second, 1)
	assertAllowed(third, 0)
	if count, err := client.Exists(ctx, third).Result(); err != nil || count != 0 {
		t.Fatalf("denied source allocated a counter: exists=%d err=%v", count, err)
	}

	// 直接让第一个窗口到期。下一次新来源必须回收索引中的过期成员，不必等一分钟。
	if err := client.PExpireAt(ctx, first, time.Unix(1, 0)).Err(); err != nil {
		t.Fatal(err)
	}
	if err := client.ZAdd(ctx, index, redis.Z{Score: 1, Member: first}).Err(); err != nil {
		t.Fatal(err)
	}
	assertAllowed(third, 1)
	if count, err := client.ZCard(ctx, index).Result(); err != nil || count != 2 {
		t.Fatalf("active source count = %d, error %v", count, err)
	}
	assertAllowed(first, 0)
}

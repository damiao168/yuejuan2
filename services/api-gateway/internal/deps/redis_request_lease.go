package deps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const requestLimiterRedisTimeout = 500 * time.Millisecond

// ScopedRequestLimiter 按认证租户和账号预占名额。释放函数只归还当前请求的名额。
type ScopedRequestLimiter interface {
	Acquire(ctx context.Context, tenantID, actorID string) (release func(), allowed bool, err error)
}

type memoryScopedRequestLimiter struct {
	mu     sync.Mutex
	limit  int
	active map[[2]string]int
}

// NewMemoryScopedRequestLimiter 为内存装配保存本实例的并发请求数。
func NewMemoryScopedRequestLimiter(limit int) ScopedRequestLimiter {
	return &memoryScopedRequestLimiter{limit: limit, active: make(map[[2]string]int)}
}

func (l *memoryScopedRequestLimiter) Acquire(ctx context.Context, tenantID, actorID string) (func(), bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	key := [2]string{tenantID, actorID}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.active[key] >= l.limit {
		return nil, false, nil
	}
	l.active[key]++
	return sync.OnceFunc(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.active[key]--
		if l.active[key] == 0 {
			delete(l.active, key)
		}
	}), true, nil
}

type redisScopedRequestLimiter struct {
	client    redis.Scripter
	keyPrefix string
	limit     int
	leaseTTL  time.Duration
}

// NewRedisScopedRequestLimiter 准备共享 Redis 的请求额度。业务前缀需独立，租约需覆盖请求处理和写出时限。
// 客户端应限制 Redis 等待时间，且不能自动重试结果不明的写入。
func NewRedisScopedRequestLimiter(client redis.Scripter, keyPrefix string, limit int, leaseTTL time.Duration) ScopedRequestLimiter {
	return redisScopedRequestLimiter{client: client, keyPrefix: keyPrefix, limit: limit, leaseTTL: leaseTTL}
}

func (l redisScopedRequestLimiter) Acquire(ctx context.Context, tenantID, actorID string) (func(), bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	key := ScopedRequestLimitKey(l.keyPrefix, tenantID, actorID)
	token := uuid.NewString()
	release := func() {
		// 请求可能已经取消。另给释放留出短时间，失败后由 Redis 租约回收。
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), requestLimiterRedisTimeout)
		defer cancel()
		if err := releaseRequestSlot.Run(releaseCtx, l.client, []string{key}, token).Err(); err != nil {
			slog.WarnContext(releaseCtx, "Redis request slot release failed", "key_prefix", l.keyPrefix)
		}
	}
	reserveCtx, cancel := context.WithTimeout(ctx, requestLimiterRedisTimeout)
	defer cancel()
	result, err := reserveRequestSlot.Run(reserveCtx, l.client, []string{key}, token, l.limit, l.leaseTTL.Milliseconds()).Int()
	if err != nil {
		// Redis 可能已写入但响应丢失，只清理本次唯一令牌。
		release()
		return nil, false, err
	}
	switch result {
	case 0:
		return nil, false, nil
	case 1:
		return release, true, nil
	default:
		release()
		return nil, false, errors.New("invalid Redis request limiter response")
	}
}

// ScopedRequestLimitKey 用业务前缀和认证主体生成键，不直接保存租户或账号 ID。
func ScopedRequestLimitKey(keyPrefix, tenantID, actorID string) string {
	digest := sha256.Sum256([]byte(tenantID + "\x00" + actorID))
	return keyPrefix + hex.EncodeToString(digest[:])
}

// 清理到期占位与分配同一脚本完成。拒绝请求不续期，键保留到最后一个占位到期。
var reserveRequestSlot = redis.NewScript(`
local key = KEYS[1]
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000 + math.floor(tonumber(clock[2]) / 1000)
redis.call('ZREMRANGEBYSCORE', key, '-inf', now)
if redis.call('ZCARD', key) >= tonumber(ARGV[2]) then return 0 end
redis.call('ZADD', key, now + tonumber(ARGV[3]), ARGV[1])
local latest = redis.call('ZRANGE', key, -1, -1, 'WITHSCORES')
redis.call('PEXPIREAT', key, latest[2])
return 1
`)

// 迟到或重复释放只删除自己的令牌，不能退掉另一条请求接手的名额。
var releaseRequestSlot = redis.NewScript(`return redis.call('ZREM', KEYS[1], ARGV[1])`)

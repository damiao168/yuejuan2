package auth

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type redisWechatEntryWindow struct{ *RedisLoginFailureLimiter }

func (l *redisWechatEntryWindow) Reserve(ctx context.Context, key string, now time.Time) (loginReservationReceipt, time.Duration, bool) {
	if l.client != nil {
		reserveCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		result, err := redisWechatWindowScript.Run(reserveCtx, l.client, []string{l.redisKey(key)}, l.limit, l.window.Milliseconds(), uuid.NewString()).Int64Slice()
		cancel()
		if err == nil && len(result) == 2 {
			switch result[0] {
			case 0:
				l.markHealthy()
				return loginReservationReceipt{}, time.Duration(max(result[1], 1)) * time.Millisecond, true
			case 1:
				l.markHealthy()
				return loginReservationReceipt{}, 0, false
			}
		}
	}
	l.markDegraded()
	receipt, retry, blocked := l.fallback.Reserve(ctx, key, now)
	// 本次 Redis 失败随结果返回，独立探针之后恢复健康也不能改变生产环境的拒绝决定。
	receipt.fallback = true
	return receipt, retry, blocked
}

func probeRedisWechatEntryWindow(ctx context.Context, client redis.UniversalClient) error {
	if client == nil {
		return errors.New("distributed wechat rate limiter is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	key := "edugrade:auth:wechat-limiter-health:" + uuid.NewString()
	for _, want := range []int64{1, 0} {
		result, err := redisWechatWindowScript.Run(ctx, client, []string{key}, 1, 1000, uuid.NewString()).Int64Slice()
		if err != nil || len(result) != 2 || result[0] != want {
			return errors.New("distributed wechat rate limiter reservation probe failed")
		}
	}
	if err := client.Del(ctx, key).Err(); err != nil {
		return errors.New("distributed wechat rate limiter cleanup probe failed")
	}
	return nil
}

// 同一条 Redis 命令用服务端时钟淘汰窗口外的记录并预占额度，多个网关实例共用同一计数。
var redisWechatWindowScript = redis.NewScript(redisLoginWindowHelpers + `
local key = KEYS[1]
local limit = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local kind = redis.call('TYPE', key).ok
-- 原固定窗口继续计数直至自然过期，升级期间保留已用额度。
if kind == 'hash' or kind == 'string' then
  local count = ensure_window(key, ARGV[2], ARGV[3])
  if count >= limit then return {0, redis.call('PTTL', key)} end
  redis.call('HINCRBY', key, 'count', 1)
  return {1, 0}
end
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000 + math.floor(tonumber(clock[2]) / 1000)
redis.call('ZREMRANGEBYSCORE', key, '-inf', now - window)
if redis.call('ZCARD', key) >= limit then
  local oldest = redis.call('ZRANGE', key, 0, 0, 'WITHSCORES')
  return {0, math.max(1, tonumber(oldest[2]) + window - now)}
end
redis.call('ZADD', key, 'NX', now, ARGV[3])
redis.call('PEXPIRE', key, window)
return {1, 0}
`)

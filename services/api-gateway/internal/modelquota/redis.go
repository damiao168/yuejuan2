package modelquota

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// RequestLimiter 在指定功能的滚动窗口内为认证租户预占一次模型请求。
type RequestLimiter interface {
	Acquire(ctx context.Context, tenantID string, limit int64) (bool, error)
}

const (
	assistantRequestPrefix   = "edugrade:model-quota:school-assistant:minute:"
	managedChatRequestPrefix = "edugrade:model-quota:managed-chat:minute:"
)

// RedisLimiter 按功能和租户统计已准入的上游调用，不跟随浏览器或网关副本分组。
type RedisLimiter struct {
	client    *redis.Client
	keyPrefix string
}

// NewRedisLimiter 保留学校助手已部署的配额键。
func NewRedisLimiter(client *redis.Client) *RedisLimiter {
	return &RedisLimiter{client: client, keyPrefix: assistantRequestPrefix}
}

// NewManagedChatRedisLimiter 共用滚动窗口脚本，通用聊天使用独立计数。
func NewManagedChatRedisLimiter(client *redis.Client) *RedisLimiter {
	return &RedisLimiter{client: client, keyPrefix: managedChatRequestPrefix}
}

func (l *RedisLimiter) Acquire(ctx context.Context, tenantID string, limit int64) (bool, error) {
	tenant, err := uuid.Parse(tenantID)
	if err != nil || tenant == uuid.Nil || limit <= 0 {
		return false, errors.New("invalid model request quota scope or limit")
	}
	if l == nil || l.client == nil {
		return false, errors.New("model request quota Redis client is unavailable")
	}
	admitted, err := reserveRequest.Run(ctx, l.client, []string{l.requestKey(tenant)}, limit, uuid.NewString()).Int()
	if err != nil {
		return false, fmt.Errorf("reserve model request quota: %w", err)
	}
	switch admitted {
	case 1:
		return true, nil
	case 0:
		return false, nil
	default:
		return false, errors.New("unexpected model request quota response")
	}
}

func (l *RedisLimiter) requestKey(tenant uuid.UUID) string {
	return l.keyPrefix + tenant.String()
}

// 同一脚本用 Redis 时钟移除窗口外的计数并预占一个位置。拒绝不刷新已有记录的过期时间。
var reserveRequest = redis.NewScript(`
local key = KEYS[1]
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000 + math.floor(tonumber(clock[2]) / 1000)
redis.call('ZREMRANGEBYSCORE', key, '-inf', now - 60000)
if redis.call('ZCARD', key) >= tonumber(ARGV[1]) then
  return 0
end
if redis.call('ZADD', key, 'NX', now, ARGV[2]) ~= 1 then
  return redis.error_reply('ERR duplicate model request quota member')
end
redis.call('PEXPIRE', key, 60000)
return 1
`)

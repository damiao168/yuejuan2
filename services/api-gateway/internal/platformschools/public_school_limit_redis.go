package platformschools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

const redisPublicSchoolPrefix = "edugrade:public-school-limit:{lookup}:"

type redisPublicSchoolReadLimiter struct {
	client redis.Scripter
}

// NewRedisPublicSchoolReadLimiter 共享公开查询额度。客户端须关闭自动重试，防止 Redis 已计数但响应丢失时重复预占。
func NewRedisPublicSchoolReadLimiter(client redis.Scripter) PublicSchoolReadLimiter {
	return redisPublicSchoolReadLimiter{client: client}
}

func (l redisPublicSchoolReadLimiter) Allow(ctx context.Context, source string) (bool, error) {
	sum := sha256.Sum256([]byte(source))
	keys := []string{redisPublicSchoolPrefix + "sources", redisPublicSchoolPrefix + "source:" + hex.EncodeToString(sum[:])}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	result, err := redisPublicSchoolWindow.Run(ctx, l.client, keys,
		publicSchoolReadQuota, publicSchoolReadWindow.Milliseconds(), publicSchoolMaxSources).Int()
	if err != nil {
		return false, err
	}
	switch result {
	case 0:
		return false, nil
	case 1:
		return true, nil
	default:
		return false, errors.New("invalid public school rate limiter response")
	}
}

// 用 Redis 时钟和同一哈希槽内的两个键。只在新来源开启窗口时回收过期来源并核对全局上限。
// 已存在的计数键不延长有效期。索引至少保留至最后一个活跃窗口到期。
var redisPublicSchoolWindow = redis.NewScript(`
local sources = KEYS[1]
local counter = KEYS[2]
local count = redis.call('GET', counter)
local quota = tonumber(ARGV[1])
if count then
  if tonumber(count) >= quota then return 0 end
  redis.call('INCR', counter)
  return 1
end

local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000 + math.floor(tonumber(clock[2]) / 1000)
redis.call('ZREMRANGEBYSCORE', sources, '-inf', now)
if redis.call('ZCARD', sources) >= tonumber(ARGV[3]) then return 0 end
local deadline = now + tonumber(ARGV[2])
redis.call('SET', counter, 1, 'PXAT', deadline)
redis.call('ZADD', sources, deadline, counter)
local latest = redis.call('ZRANGE', sources, -1, -1, 'WITHSCORES')
redis.call('PEXPIREAT', sources, latest[2])
return 1
`)

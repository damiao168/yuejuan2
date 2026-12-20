package schoolassistant

import (
	"time"

	"edugrade-enterprise/services/api-gateway/internal/deps"
	"github.com/redis/go-redis/v9"
)

const (
	conversationLimit   = 5
	conversationTimeout = 3 * time.Minute
	conversationPrefix  = "edugrade:school-assistant:conversations:"
	// 占位覆盖既有对话和写出时限，异常退出后仍会自动回收。
	conversationLeaseTTL = 4 * time.Minute
)

// ConversationLimiter 按认证租户和账号限制学校助手对话。
type ConversationLimiter = deps.ScopedRequestLimiter

func newMemoryConversationLimiter() ConversationLimiter {
	return deps.NewMemoryScopedRequestLimiter(conversationLimit)
}

// NewRedisConversationLimiter 为共享同一 Redis 的网关限制学校助手对话。
func NewRedisConversationLimiter(client redis.Scripter) ConversationLimiter {
	return deps.NewRedisScopedRequestLimiter(client, conversationPrefix, conversationLimit, conversationLeaseTTL)
}

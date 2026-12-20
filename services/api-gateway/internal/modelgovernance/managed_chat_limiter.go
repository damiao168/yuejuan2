package modelgovernance

import (
	"time"

	"edugrade-enterprise/services/api-gateway/internal/deps"
	"github.com/redis/go-redis/v9"
)

const (
	managedChatLimit          = 5
	managedChatRequestTimeout = 13 * time.Minute
	managedChatLimitPrefix    = "edugrade:managed-chat:conversations:"
	// 现有模型客户端最长 12 分钟。请求总时限覆盖准备和生成，租约还留出 SSE 写出时间。
	managedChatLeaseTTL = 14 * time.Minute
)

// NewRedisManagedChatLimiter 为同步和流式托管聊天创建每账号的共享并发额度。
func NewRedisManagedChatLimiter(client redis.Scripter) deps.ScopedRequestLimiter {
	return deps.NewRedisScopedRequestLimiter(client, managedChatLimitPrefix, managedChatLimit, managedChatLeaseTTL)
}

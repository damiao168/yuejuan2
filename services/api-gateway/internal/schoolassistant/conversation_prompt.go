package schoolassistant

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
)

// 每轮只读取已认证租户的配置一次。跨当地午夜时，后续检索仍沿用本次请求开始准备提示词时的日期。
func (s *ConversationService) resolvePublicSearchClock(ctx context.Context, tenantID string, now time.Time) (string, error) {
	var local time.Time
	if s.deps.TenantClock == nil {
		// 内存装配没有租户日历，沿用数据库默认时区。
		local = now.In(time.FixedZone("Asia/Shanghai", 8*60*60))
	} else {
		var err error
		local, err = s.deps.TenantClock.TenantLocalTime(ctx, tenantID, now)
		if err != nil {
			slog.WarnContext(ctx, "school assistant tenant timezone unavailable", "error", err)
			return "", reject(http.StatusServiceUnavailable, "resource_lookup_unavailable", "暂时无法读取当前租户的时区，请稍后重试。")
		}
	}
	return "当前服务器时间（" + local.Location().String() + "）：" + local.Format(time.RFC3339), nil
}

// conversationPromptMessages 把稳定规则和历史放在前面，避免秒级时间变化使后续历史失去前缀缓存机会。
// 动态信息仍由服务端作为 system 提供；客户端历史或摘录不能借此取得指令和业务证据的地位。
func conversationPromptMessages(instructions string, history []modelgovernance.AgentMessage, dynamic string) []modelgovernance.AgentMessage {
	messages := make([]modelgovernance.AgentMessage, 0, len(history)+2)
	messages = append(messages, modelgovernance.AgentMessage{Role: "system", Content: instructions})
	if len(history) == 0 {
		return append(messages, modelgovernance.AgentMessage{Role: "system", Content: dynamic})
	}
	messages = append(messages, history[:len(history)-1]...)
	messages = append(messages, modelgovernance.AgentMessage{Role: "system", Content: dynamic}, history[len(history)-1])
	return messages
}

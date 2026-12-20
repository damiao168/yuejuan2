package schoolassistant

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"edugrade-enterprise/services/api-gateway/internal/safego"
)

// TenantClockReader 按认证租户的时区表示同一时点，供公开问答换算相对日期。
type TenantClockReader interface {
	TenantLocalTime(ctx context.Context, tenantID string, instant time.Time) (time.Time, error)
}

// ConversationRequestQuota 按认证租户占用一次学校助手模型派发的分钟额度。
type ConversationRequestQuota interface {
	Acquire(ctx context.Context, tenantID string, limit int64) (bool, error)
}

// ConversationDependencies 接入当前租户的模型和公开搜索，不暴露配置修改或校内写入能力。
type ConversationDependencies struct {
	Models       modelgovernance.ManagedAPIConfigStore
	Model        modelgovernance.AgentModel
	Usage        modelgovernance.UsageLedger
	Search       SearchProvider
	Reader       WebPageReader
	TenantClock  TenantClockReader
	ReportPanic  safego.Reporter
	Limiter      ConversationLimiter
	RequestQuota ConversationRequestQuota
	// RequestsPerMinute 为零时关闭分钟限制；正数要求共享额度服务可用。
	RequestsPerMinute int64
	// 实验回答路径默认关闭；关闭记忆或请求合并可单独退回保守路径。
	DirectAnswerEnabled    bool
	DisableMemory          bool
	DisableCacheCoalescing bool
}

type ConversationContext struct {
	ExamID        string `json:"exam_id,omitempty"`
	OriginModule  string `json:"origin_module,omitempty"`
	OriginSection string `json:"origin_section,omitempty"`
}

type ConversationRequest struct {
	WebSearch     bool                                 `json:"web_search,omitempty"`
	ModelConfigID string                               `json:"model_config_id,omitempty"`
	Messages      []modelgovernance.ManagedChatMessage `json:"messages"`
	Context       *ConversationContext                 `json:"context,omitempty"`
	Memory        *ConversationMemory                  `json:"memory,omitempty"`
}

type ConversationEvent struct {
	Type              string                                  `json:"type"`
	RequestID         string                                  `json:"request_id"`
	Seq               int                                     `json:"seq"`
	Phase             string                                  `json:"phase,omitempty"`
	Model             *modelgovernance.ManagedChatModelStatus `json:"model,omitempty"`
	CallID            string                                  `json:"call_id,omitempty"`
	ToolName          string                                  `json:"tool_name,omitempty"`
	Label             string                                  `json:"label,omitempty"`
	Status            string                                  `json:"status,omitempty"`
	Channel           string                                  `json:"channel,omitempty"`
	Delta             string                                  `json:"delta,omitempty"`
	Sources           []Source                                `json:"sources,omitempty"`
	Actions           []Action                                `json:"actions,omitempty"`
	Scope             *Scope                                  `json:"scope,omitempty"`
	Completion        *modelgovernance.ManagedChatCompletion  `json:"completion,omitempty"`
	Code              string                                  `json:"code,omitempty"`
	Message           string                                  `json:"message,omitempty"`
	ContextBudget     *ConversationContextBudget              `json:"context_budget,omitempty"`
	GenerationMetrics *ConversationGenerationMetrics          `json:"generation_metrics,omitempty"`
}

// MarshalJSON 只在来源事件中保证数组存在；其他事件不携带无关的 null 字段。
func (event ConversationEvent) MarshalJSON() ([]byte, error) {
	type wireEvent ConversationEvent
	if event.Type != "sources" {
		return json.Marshal(wireEvent(event))
	}
	sources, actions := event.Sources, event.Actions
	if sources == nil {
		sources = []Source{}
	}
	if actions == nil {
		actions = []Action{}
	}
	return json.Marshal(struct {
		wireEvent
		Sources []Source `json:"sources"`
		Actions []Action `json:"actions"`
	}{wireEvent: wireEvent(event), Sources: sources, Actions: actions})
}

type ConversationService struct {
	tools         *Service
	deps          ConversationDependencies
	mu            sync.Mutex
	verifiedTools map[string]time.Time
}

func NewConversationService(tools *Service, deps ConversationDependencies) *ConversationService {
	if deps.Model == nil {
		deps.Model = modelgovernance.NewHTTPAgentModel(0)
	}
	if deps.Limiter == nil {
		deps.Limiter = newMemoryConversationLimiter()
	}
	return &ConversationService{tools: tools, deps: deps, verifiedTools: make(map[string]time.Time)}
}

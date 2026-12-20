package modelgovernance

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/logger"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

const modelUsageWriteTimeout = 3 * time.Second

var errModelUsageMetadata = errors.New("invalid model usage metadata")

type ModelUsageEvent struct {
	TenantID              string
	SchoolID              string
	RequestID             string
	Feature               string
	AgentRole             string
	ProviderKey           string
	ModelName             string
	RequestCount          int64
	InputTokens           int64
	OutputTokens          int64
	CachedInputTokens     int64
	ReasoningTokens       int64
	TotalTokens           int64
	EstimatedCostMicroUSD int64
	Status                string
	OccurredAt            time.Time
	Metadata              map[string]any
}

// UsageLedger 用租户、请求和功能标识同一事件，重复提交不得重复累加用量。
type UsageLedger interface {
	RecordModelUsage(context.Context, ModelUsageEvent) error
}

func normalizeModelUsageEvent(event ModelUsageEvent) ModelUsageEvent {
	if event.RequestCount <= 0 {
		event.RequestCount = 1
	}
	if event.TotalTokens == 0 {
		event.TotalTokens = event.InputTokens + event.OutputTokens
	}
	if event.OccurredAt.IsZero() {
		event.OccurredAt = time.Now().UTC()
	}
	return event
}

// RecordModelUsage 按事件幂等键写入事实，数据库只在首次插入时累加日用量。
func (s *PostgresStore) RecordModelUsage(ctx context.Context, event ModelUsageEvent) error {
	event = normalizeModelUsageEvent(event)
	metadata, err := json.Marshal(nonNilMap(event.Metadata))
	if err != nil {
		return errModelUsageMetadata
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO model_usage_event(
  tenant_id,school_id,request_id,feature,agent_role,provider_key,model_name,
  request_count,input_tokens,output_tokens,cached_input_tokens,reasoning_tokens,total_tokens,
  estimated_cost_microusd,status,occurred_at,metadata
)
SELECT $1::uuid,COALESCE(NULLIF($2,'')::uuid,(SELECT id FROM school WHERE tenant_id=$1::uuid AND deleted_at IS NULL ORDER BY created_at,id LIMIT 1)),
  $3,$4,NULLIF($5,''),$6,$7,$8,$9,$10,$11,$12,$13,NULLIF($14,0),$15,$16,$17::jsonb
ON CONFLICT (tenant_id,request_id,feature) DO NOTHING`,
		event.TenantID, event.SchoolID, event.RequestID, event.Feature, event.AgentRole, event.ProviderKey, event.ModelName,
		event.RequestCount, event.InputTokens, event.OutputTokens, event.CachedInputTokens, event.ReasoningTokens, event.TotalTokens,
		event.EstimatedCostMicroUSD, event.Status, event.OccurredAt, string(metadata))
	return err
}

// RecordUsage 处理已发出的模型调用的账本写入。客户端断开后仍保留已授权的租户作用域。
// 临时数据库故障只在同一次限时操作内用原事件重试，耗尽后记录告警。
func RecordUsage(ctx context.Context, ledger UsageLedger, event ModelUsageEvent) {
	if ledger == nil {
		return
	}
	if strings.TrimSpace(event.RequestID) == "" {
		logModelUsageFailure(ctx, event, "missing_request_id", 0)
		return
	}
	event = normalizeModelUsageEvent(event)
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), modelUsageWriteTimeout)
	defer cancel()

	attempts := 1
	err := ledger.RecordModelUsage(writeCtx, event)
	if err == nil {
		return
	}
	code, retry := modelUsageWriteError(err)
	if retry && writeCtx.Err() == nil {
		attempts++
		err = ledger.RecordModelUsage(writeCtx, event)
		if err == nil {
			return
		}
		code, _ = modelUsageWriteError(err)
	}
	logModelUsageFailure(ctx, event, code, attempts)
}

func modelUsageWriteError(err error) (code string, retry bool) {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded", false
	case errors.Is(err, context.Canceled):
		return "canceled", false
	case errors.Is(err, errModelUsageMetadata):
		return "invalid_metadata", false
	case errors.As(err, &pgErr):
		switch pgErr.Code {
		case "40001", "40P01", "55P03", "08003", "08006", "57P01", "57P02", "57P03":
			return "postgres_" + pgErr.Code, true
		default:
			return "postgres_" + pgErr.Code, false
		}
	case pgconn.SafeToRetry(err):
		return "database_connection", true
	default:
		return "write_failed", false
	}
}

func logModelUsageFailure(ctx context.Context, event ModelUsageEvent, code string, attempts int) {
	// 数据库错误正文可能包含整行数据；只输出类别、尝试次数及可核对的 UUID。
	attrs := []slog.Attr{slog.String("event", "model_usage_recording_failed"), slog.String("feature", event.Feature),
		slog.String("error_code", code), slog.Int("attempts", attempts)}
	if id, err := uuid.Parse(event.TenantID); err == nil {
		attrs = append(attrs, slog.String("tenant_id", id.String()))
	}
	if id, err := uuid.Parse(event.RequestID); err == nil {
		attrs = append(attrs, slog.String("usage_request_id", id.String()))
	}
	slog.LogAttrs(ctx, slog.LevelWarn, "model usage recording failed", attrs...)
}

func (h *Handler) recordUsage(ctx context.Context, event ModelUsageEvent) {
	ledger, _ := h.store.(UsageLedger)
	if strings.TrimSpace(event.RequestID) == "" {
		event.RequestID = logger.RequestID(ctx)
	}
	RecordUsage(ctx, ledger, event)
}

var _ UsageLedger = (*PostgresStore)(nil)

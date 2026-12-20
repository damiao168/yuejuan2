package idempotency

import (
	"context"
	"errors"
	"time"
)

var (
	ErrKeyConflict       = errors.New("idempotency key reused with a different request")
	ErrInProgress        = errors.New("idempotent operation is in progress")
	errReplayUnavailable = errors.New("idempotent response unavailable for replay")
)

type BeginInput struct {
	TenantID      string
	ActorID       string
	Method        string
	Route         string
	Key           string
	RequestHash   string
	RequestBody   []byte
	ExpiresAt     time.Time
	AllowTakeover bool
	StaleBefore   time.Time
	// 仅活动授权可以预留或接管命令。历史提交只可查询原收据。
	replayOnly bool
	// 首选指纹不匹配时才核对兼容版本；常规新指纹重放不序列化所有分派 ID。
	matchesCompatibleRequestHash func(string) (bool, error)
	reservationID                string
}

// WithReservation 将 Begin 返回的执行权绑定给 Complete 和 Abort；仅在取得执行权后调用。
// 接管旧指纹的记录时，同时沿用原指纹。
func (input BeginInput) WithReservation(record Record) BeginInput {
	input.reservationID = record.reservationID
	if record.RequestHash != "" {
		input.RequestHash = record.RequestHash
	}
	return input
}

func (input BeginInput) checkRequestHash(storedHash string) error {
	if storedHash == input.RequestHash {
		return nil
	}
	if input.matchesCompatibleRequestHash != nil {
		matches, err := input.matchesCompatibleRequestHash(storedHash)
		if err != nil || matches {
			return err
		}
	}
	return ErrKeyConflict
}

type Record struct {
	State           string
	RequestHash     string
	RequestBody     []byte
	ResponseStatus  int
	ResponseHeaders map[string]string
	ResponseBody    []byte
	UpdatedAt       time.Time
	// 同一指纹每次重新预留或接管都取得新标识，旧执行者不能保存响应或释放新预留。
	reservationID string
}

type Store interface {
	// Begin 返回的布尔值表示是否取得执行权；为 false 时只能重放已有结果。
	Begin(ctx context.Context, input BeginInput) (Record, bool, error)
	// Complete 和 Abort 必须使用 WithReservation 绑定执行权。预留被接管或替换后，原执行者不能改动记录。
	Complete(ctx context.Context, input BeginInput, status int, headers map[string]string, body []byte) error
	Abort(ctx context.Context, input BeginInput) error
}

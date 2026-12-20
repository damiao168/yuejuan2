package processing

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type ProjectorOptions struct {
	Owner        string
	LeaseTTL     time.Duration
	PollInterval time.Duration
	BaseBackoff  time.Duration
	MaxBackoff   time.Duration
}

type Projector struct {
	store   ProjectionStore
	options ProjectorOptions
}

func NewProjector(store ProjectionStore, options ProjectorOptions) *Projector {
	// 默认值保证后台投影即使未配置参数也有有限租约、轮询间隔和重试退避。
	if options.Owner == "" {
		options.Owner = fmt.Sprintf("processing-projector-%d", time.Now().UTC().UnixNano())
	}
	if options.LeaseTTL <= 0 {
		options.LeaseTTL = 30 * time.Second
	}
	if options.PollInterval <= 0 {
		options.PollInterval = time.Second
	}
	if options.BaseBackoff <= 0 {
		options.BaseBackoff = time.Second
	}
	if options.MaxBackoff <= 0 {
		options.MaxBackoff = 5 * time.Minute
	}
	return &Projector{store: store, options: options}
}

func (p *Projector) RunOnce(ctx context.Context) (bool, error) {
	// 一次循环只处理一个租约；应用失败后保留版本并写入退避时间，避免忙等重试。
	if p == nil || p.store == nil {
		return false, ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	refresh, ok, err := p.store.ClaimProjection(ctx, p.options.Owner, p.options.LeaseTTL)
	if err != nil || !ok {
		return false, err
	}
	if err = p.store.ApplyProjection(ctx, p.options.Owner, refresh); err != nil {
		backoff := p.backoff(refresh.AttemptCount)
		if ctx.Err() != nil {
			// 停机取消已回滚本次投影，后续副本可以立即接手。
			backoff = 0
		}
		// 停机也可能发生在确认失败时。独立的短时上下文保留维护作用域，让失败记录按原租约提交。
		markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		markErr := p.store.FailProjection(markCtx, p.options.Owner, refresh, err.Error(), backoff)
		return true, errors.Join(err, markErr)
	}
	return true, nil
}

func (p *Projector) Run(ctx context.Context, onError func(error)) {
	// 没有可处理版本时定时轮询；收到取消信号立即停止，不再领取新租约。
	for {
		worked, err := p.RunOnce(ctx)
		if err != nil && onError != nil && !errors.Is(err, context.Canceled) {
			onError(err)
		}
		if ctx.Err() != nil {
			return
		}
		if worked {
			continue
		}
		timer := time.NewTimer(p.options.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (p *Projector) backoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := p.options.BaseBackoff
	for index := 1; index < attempt && delay < p.options.MaxBackoff; index++ {
		delay *= 2
		if delay >= p.options.MaxBackoff {
			return p.options.MaxBackoff
		}
	}
	return delay
}

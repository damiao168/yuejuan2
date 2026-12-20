package safego

import (
	"context"
	"fmt"
	"sync"
)

// Group 限制并发任务数，并在调用方取消后提供统一的排空入口。
// 第一个故障通知调用方，由调用方决定停机顺序。
type Group struct {
	ctx    context.Context
	cancel context.CancelFunc
	report Reporter
	slots  chan struct{}

	mu      sync.Mutex
	running sync.WaitGroup
	done    chan struct{}

	firstFailure sync.Once
	failure      chan error
}

// NewGroup 创建共享子上下文，limit 指定允许同时执行的任务数。
func NewGroup(ctx context.Context, report Reporter, limit int) *Group {
	ctx, cancel := context.WithCancel(ctx)
	return &Group{
		ctx: ctx, cancel: cancel, report: report,
		slots: make(chan struct{}, limit), failure: make(chan error, 1),
	}
}

// TryGo 在有空位时启动任务。并发已满、上下文已取消或已开始等待时直接返回 false。
// Group 不积压尚未启动的任务，调用方可自行选择重试或停止提交。
func (g *Group) TryGo(name string, fn func(context.Context) error) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.done != nil || g.ctx.Err() != nil {
		return false
	}
	select {
	case g.slots <- struct{}{}:
	default:
		return false
	}
	g.running.Go(func() {
		defer func() { <-g.slots }()
		err := Run(g.ctx, g.report, name, func() error { return fn(g.ctx) })
		if err != nil && g.ctx.Err() == nil {
			g.firstFailure.Do(func() { g.failure <- fmt.Errorf("background task %s: %w", name, err) })
		}
	})
	return true
}

// Failure 只通知取消前观察到的第一个任务错误。通道保持打开，调用方可和停机信号一起等待。
func (g *Group) Failure() <-chan error { return g.failure }

// Cancel 取消所有已接收任务的上下文。
func (g *Group) Cancel() { g.cancel() }

// Wait 停止接收新任务，等待已接收任务执行完毕。等待超时后仍可再次调用。
func (g *Group) Wait(ctx context.Context) error {
	g.mu.Lock()
	if g.done == nil {
		g.done = make(chan struct{})
		// 标记开始等待后，TryGo 不再增加计数。重复等待复用同一个完成通道。
		go func() {
			g.running.Wait()
			close(g.done)
		}()
	}
	done := g.done
	g.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

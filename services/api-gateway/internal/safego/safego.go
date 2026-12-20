// Package safego 把后台执行边界中的 panic 转成可处理的失败。
package safego

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
)

var ErrPanic = errors.New("background execution panicked")

// Reporter 接收代码内固定的任务名称和截断堆栈。panic 值可能包含输入，不写入日志。
type Reporter func(ctx context.Context, name string, stack string)

// Run 在当前协程执行任务。调用方负责把错误送回协调器、关闭管道或按租约结算。
func Run(ctx context.Context, report Reporter, name string, fn func() error) (err error) {
	defer func() {
		if recover() == nil {
			return
		}
		err = ErrPanic
		stack := debug.Stack()
		if len(stack) > 8192 {
			stack = stack[:8192]
		}
		if report != nil {
			report(ctx, name, string(stack))
			return
		}
		slog.ErrorContext(ctx, "background execution panicked", "worker", name, "stack", string(stack))
	}()
	return fn()
}

// Go 启动任务并通过缓冲通道返回结果。完成回调在发送结果前运行，接收正常错误或 ErrPanic，
// 因而可以先关闭管道、通知等待方或取消关联操作。调用方负责取消和排空。
func Go(ctx context.Context, report Reporter, name string, fn func(context.Context) error, complete ...func(error)) <-chan error {
	done := make(chan error, 1)
	go func() {
		defer close(done)
		err := Run(ctx, report, name, func() error { return fn(ctx) })
		for _, notify := range complete {
			if notifyErr := Run(ctx, report, name, func() error {
				notify(err)
				return nil
			}); notifyErr != nil {
				err = errors.Join(err, notifyErr)
			}
		}
		done <- err
	}()
	return done
}

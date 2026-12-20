package server

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/safego"
)

func TestBackgroundWorkerReportsUnexpectedLoopFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := backgroundWorkers{}
	w.start("paper_parse", func(context.Context) { panic("synthetic fixture panic") })
	w.launch(ctx, func(context.Context, string, string) {})
	select {
	case err := <-w.group.Failure():
		if !errors.Is(err, safego.ErrPanic) || !strings.Contains(err.Error(), "paper_parse") {
			t.Fatalf("unexpected worker failure: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("supervisor did not receive loop failure")
	}
	if err := w.stop(time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestBackgroundWorkerCancelsLoopsBeforeWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := backgroundWorkers{}
	drained := make(chan struct{})
	// 模拟一个循环等另一个循环释放资源，串行取消会使第一个一直等到停机超时。
	w.start("first", func(ctx context.Context) { <-ctx.Done(); <-drained })
	w.start("second", func(ctx context.Context) { <-ctx.Done(); close(drained) })
	w.launch(ctx, nil)
	if err := w.stop(time.Second); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-w.group.Failure():
		t.Fatalf("normal cancellation reported as loop failure: %v", err)
	default:
	}
}

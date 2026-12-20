package safego

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestGoCompletesAfterPanicBeforePublishingResult(t *testing.T) {
	reported := make(chan string, 1)
	finalized := make(chan error, 1)
	done := Go(t.Context(), func(_ context.Context, name, _ string) {
		reported <- name
	}, "read", func(context.Context) error {
		panic("injected input")
	}, func(err error) {
		finalized <- err
	})
	if err := <-done; !errors.Is(err, ErrPanic) {
		t.Fatalf("managed task returned %v, want panic error", err)
	}
	select {
	case err := <-finalized:
		if !errors.Is(err, ErrPanic) {
			t.Fatalf("completion returned %v, want panic error", err)
		}
	default:
		t.Fatal("completed task left cleanup outstanding")
	}
	if name := <-reported; name != "read" {
		t.Fatalf("reported %s, want read", name)
	}
}

func TestGroupBoundsWorkAndRejectsNewTasksWhileDraining(t *testing.T) {
	g := NewGroup(t.Context(), nil, 1)
	t.Cleanup(g.Cancel)
	first, released := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(released) })
	defer release()
	if !g.TryGo("first", func(ctx context.Context) error {
		close(first)
		<-ctx.Done()
		<-released
		return ctx.Err()
	}) {
		t.Fatal("first task not accepted")
	}
	<-first
	unexpected := func(context.Context) error { return errors.New("unexpected task") }
	if g.TryGo("excess", unexpected) {
		t.Fatal("task exceeding concurrency limit was accepted")
	}
	// 等待超时不能让后续提交穿过停机边界；再次等待仍等同一批已接收任务。
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := g.Wait(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("first wait result: %v", err)
	}
	g.Cancel()
	if g.TryGo("late", unexpected) {
		t.Fatal("task accepted during drain")
	}
	release()
	deadline, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if err := g.Wait(deadline); err != nil {
		t.Fatalf("second wait did not observe drain: %v", err)
	}
}

func TestGroupReportsFirstFailureAndWaitsForAllTasks(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	reported := make(chan string, 1)
	g := NewGroup(ctx, func(_ context.Context, name, stack string) {
		if stack == "" || strings.Contains(stack, "synthetic private panic") {
			t.Error("panic report must contain a bounded stack without the payload")
		}
		reported <- name
	}, 2)
	defer g.Cancel()
	second := make(chan struct{})
	if !g.TryGo("second", func(context.Context) error {
		select {
		case <-second:
			return errors.New("second failure")
		case <-ctx.Done():
			return ctx.Err()
		}
	}) || !g.TryGo("first", func(context.Context) error { panic("synthetic private panic") }) {
		t.Fatal("both tasks must start before either completes")
	}
	select {
	case err := <-g.Failure():
		if !errors.Is(err, ErrPanic) || !strings.Contains(err.Error(), "first") {
			t.Fatalf("first failure = %v", err)
		}
	case <-ctx.Done():
		t.Fatal("first failure was not delivered")
	}
	if name := <-reported; name != "first" {
		t.Fatalf("reported panic for %s", name)
	}
	close(second)
	if err := g.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-g.Failure():
		t.Fatalf("second failure replaced first failure: %v", err)
	default:
	}
}

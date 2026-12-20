package workerruntime

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWorkerAttemptRetentionKeepsFailedCursorAndRestartsSweep(t *testing.T) {
	start := time.Unix(300, 0)
	ticks := make(chan time.Time, 6)
	for _, tick := range []time.Time{
		start, start.Add(30 * time.Second), start.Add(time.Minute),
		start.Add(time.Hour), start.Add(time.Minute + attemptRetentionRescanInterval),
	} {
		ticks <- tick
	}
	close(ticks)
	pageEnd := &AttemptRetentionCursor{}
	transient := errors.New("fake database unavailable")
	expected := []struct {
		cursor *AttemptRetentionCursor
		batch  AttemptRetentionBatch
		err    error
	}{
		{nil, AttemptRetentionBatch{Scanned: 2000, Deleted: 2, Next: pageEnd}, nil},
		{pageEnd, AttemptRetentionBatch{}, transient},
		{pageEnd, AttemptRetentionBatch{Scanned: 1, Deleted: 1}, nil},
		{nil, AttemptRetentionBatch{Scanned: 1}, nil},
	}
	calls, reports := 0, 0
	RunAttemptRetention(t.Context(), ticks, func(_ context.Context, cursor *AttemptRetentionCursor, limit int) (AttemptRetentionBatch, error) {
		if calls >= len(expected) {
			t.Fatal("additional batch was executed during cooldown")
		}
		step := expected[calls]
		calls++
		if cursor != step.cursor || limit != 2000 {
			t.Fatalf("batch %d cursor=%p limit=%d, want cursor=%p limit=2000", calls, cursor, limit, step.cursor)
		}
		return step.batch, step.err
	}, func(batch AttemptRetentionBatch, err error) {
		step := expected[reports]
		reports++
		if batch != step.batch || !errors.Is(err, step.err) {
			t.Fatalf("reported batch=%#v err=%v, want batch=%#v err=%v", batch, err, step.batch, step.err)
		}
	})
	if calls != len(expected) || reports != len(expected) {
		t.Fatalf("calls=%d reports=%d, want %d each", calls, reports, len(expected))
	}
}

func TestWorkerAttemptRetentionStopsWithoutNewBatchAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ticks := make(chan time.Time, 1)
	ticks <- time.Unix(300, 0)
	RunAttemptRetention(ctx, ticks, func(context.Context, *AttemptRetentionCursor, int) (AttemptRetentionBatch, error) {
		t.Fatal("a queued tick started a batch during shutdown")
		return AttemptRetentionBatch{}, nil
	}, func(AttemptRetentionBatch, error) {
		t.Fatal("reported a batch after cancellation")
	})
}

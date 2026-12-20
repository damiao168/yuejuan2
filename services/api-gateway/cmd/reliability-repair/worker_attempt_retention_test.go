package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestWorkerAttemptRetentionPreviewRejectsUnboundedOrMutatingFlags(t *testing.T) {
	const secret = "synthetic-worker-attempt-password"
	t.Setenv("EDUGRADE_DATABASE_URL", "postgres://fixture:"+secret+"@localhost/test?sslmode="+secret)
	var output, help bytes.Buffer
	if err := reportWorkerAttemptRetention([]string{"--help"}, &output, &help); err != nil ||
		!strings.Contains(help.String(), "-max-batches") || strings.Contains(help.String(), secret) {
		t.Fatalf("incorrect help or exposed DSN: %v", err)
	}
	for _, args := range [][]string{{"--max-batches=0"}, {"--max-batches=11"}, {"--apply=" + secret}, {secret}, nil} {
		err := reportWorkerAttemptRetention(args, &output, &help)
		if err == nil || strings.Contains(err.Error(), secret) || output.Len() != 0 {
			t.Fatal("invalid preview invocation produced a report or exposed a DSN")
		}
	}
}

func TestWorkerAttemptRetentionPreviewCountsPagesWithoutExposingCursor(t *testing.T) {
	for _, maxBatches := range []int{1, 2, 3} {
		calls := 0
		next := new(workerruntime.AttemptRetentionCursor)
		preview := func(_ context.Context, after *workerruntime.AttemptRetentionCursor, limit int) (workerruntime.AttemptRetentionPreview, error) {
			calls++
			if limit != workerruntime.MaxAttemptRetentionBatch {
				t.Fatalf("preview scan limit was %d", limit)
			}
			if calls == 1 && after == nil {
				return workerruntime.AttemptRetentionPreview{Scanned: 2000, Next: next}, nil
			}
			if calls == 2 && after == next {
				return workerruntime.AttemptRetentionPreview{Scanned: 10, Candidates: 4}, nil
			}
			t.Fatal("unexpected preview cursor")
			return workerruntime.AttemptRetentionPreview{}, nil
		}
		report, err := collectWorkerAttemptRetentionReport(t.Context(), preview, maxBatches)
		if err != nil || calls != min(maxBatches, 2) {
			t.Fatalf("preview did not reach expected page boundary: %d pages, %v", calls, err)
		}
		encoded, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		want := `{"scanned":2010,"candidates":4,"has_more":false}`
		if maxBatches == 1 {
			want = `{"scanned":2000,"candidates":0,"has_more":true}`
		}
		if string(encoded) != want {
			t.Fatalf("unexpected preview report: %s", encoded)
		}
	}
}

func TestWorkerAttemptRetentionPreviewDoesNotReturnPartialCountsOnError(t *testing.T) {
	failure := errors.New("synthetic failed second page")
	preview := func(_ context.Context, after *workerruntime.AttemptRetentionCursor, _ int) (workerruntime.AttemptRetentionPreview, error) {
		if after == nil {
			return workerruntime.AttemptRetentionPreview{Scanned: 2000, Candidates: 2, Next: new(workerruntime.AttemptRetentionCursor)}, nil
		}
		return workerruntime.AttemptRetentionPreview{}, failure
	}
	report, err := collectWorkerAttemptRetentionReport(t.Context(), preview, 2)
	if !errors.Is(err, failure) || report != (workerAttemptRetentionReport{}) {
		t.Fatalf("preview returned incomplete counts: %+v, %v", report, err)
	}
}

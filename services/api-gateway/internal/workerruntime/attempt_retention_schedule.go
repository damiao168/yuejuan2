package workerruntime

import (
	"context"
	"time"
)

const attemptRetentionRescanInterval = 6 * time.Hour

// RunAttemptRetention 每次维护时钟只提交一页，扫描完毕后间隔复查跳锁和新过期数据。
func RunAttemptRetention(ctx context.Context, ticks <-chan time.Time,
	prune func(context.Context, *AttemptRetentionCursor, int) (AttemptRetentionBatch, error),
	report func(AttemptRetentionBatch, error),
) {
	var cursor *AttemptRetentionCursor
	var scanAfter time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now, ok := <-ticks:
			if !ok || ctx.Err() != nil {
				return
			}
			if now.Before(scanAfter) {
				continue
			}
			batch, err := prune(ctx, cursor, MaxAttemptRetentionBatch)
			if ctx.Err() != nil {
				return
			}
			report(batch, err)
			if err != nil {
				// 失败批次没有提交，下一次仍从原位置开始。
				continue
			}
			cursor = batch.Next
			if cursor == nil {
				// 本轮完成；下一轮从头扫描，当时跳过的锁定行可以重新成为候选。
				scanAfter = now.Add(attemptRetentionRescanInterval)
			}
		}
	}
}

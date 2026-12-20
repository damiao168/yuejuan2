package server

import (
	"context"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/captureupload"
)

func (i *Infrastructure) startCaptureUploadCleanup(workers *backgroundWorkers) {
	aborter, ok := i.ObjectStore.(captureupload.MultipartAborter)
	store := captureupload.NewPostgresStore(i.DB)
	workers.start("capture_upload_cleanup", func(ctx context.Context) {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				batch, cancel := context.WithTimeout(ctx, 30*time.Second)
				if _, err := store.CleanupLegacyUploads(batch, 10); err != nil && ctx.Err() == nil {
					i.Logger.Warn(ctx, "legacy capture upload cleanup failed", map[string]any{"event": "capture_legacy_upload_cleanup_failed"})
				}
				if !ok {
					cancel()
					continue
				}
				count, err := store.CleanupNativeUploads(batch, aborter, 50)
				cancel()
				if err != nil && ctx.Err() == nil {
					// 存储异常可能包含对象路径。保留计数和稳定事件名，不记录原始异常。
					i.Logger.Warn(ctx, "capture native upload cleanup failed", map[string]any{
						"event": "capture_native_upload_cleanup_failed", "cleaned": count,
					})
				}
			}
		}
	})
}

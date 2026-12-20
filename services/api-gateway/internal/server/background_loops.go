package server

import (
	"context"
	"errors"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/outbox"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/processing"
	"github.com/google/uuid"
)

// 挑战保留原有一天过期宽限；清理移出匿名写入路径，每次只处理一批，并在数据库关闭前取消。
func (i *Infrastructure) startWechatChallengeCleanup(workers *backgroundWorkers) {
	if !i.Config.Auth.WechatEnabled {
		return
	}
	store := auth.NewPostgresStore(i.DB)
	workers.start("wechat_challenge_cleanup", func(ctx context.Context) {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				batchCtx, cancelBatch := context.WithTimeout(ctx, 4*time.Second)
				_, err := store.DeleteExpiredWechatLoginChallenges(batchCtx)
				cancelBatch()
				if err != nil && ctx.Err() == nil {
					i.Logger.Error(ctx, "expired wechat login challenge cleanup failed", map[string]any{
						"event": "wechat_challenge_cleanup_failed", "error": err.Error(),
					})
				}
			}
		}
	})
}

// 清理只处理过期完成记录，多实例用行锁分批认领。停止时先取消清理，再由基础设施关闭数据库。
func (i *Infrastructure) startIdempotencyCleanup(workers *backgroundWorkers) {
	store := idempotency.NewPostgresStore(i.DB)
	workers.start("idempotency_cleanup", func(ctx context.Context) {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				batchCtx, cancelBatch := context.WithTimeout(ctx, 4*time.Second)
				_, err := store.DeleteExpiredCompleted(batchCtx)
				cancelBatch()
				if err != nil && ctx.Err() == nil {
					i.Logger.Error(ctx, "expired idempotency response cleanup failed", map[string]any{
						"event": "idempotency_cleanup_failed", "error": err.Error(),
					})
				}
			}
		}
	})
}

// 普通巡检只生成报告。各类直传按自己的来源和签名宽限回收，使用维护连接处理各租户意图。
func (i *Infrastructure) startFileReconciliation(workers *backgroundWorkers) {
	cfg := i.Config
	if cfg.Files.ReconciliationInterval <= 0 {
		return
	}
	storage, supportsUploads := i.ObjectStore.(files.WorkerUploadStorage)
	cleanupUploads := supportsUploads && storage.SupportsWorkerDirectUpload()
	workers.start("file_reconciliation", func(reconciliationContext context.Context) {
		ticker := time.NewTicker(cfg.Files.ReconciliationInterval)
		defer ticker.Stop()
		for {
			select {
			case <-reconciliationContext.Done():
				return
			case <-ticker.C:
				if cleanupUploads {
					_, qualityErr := i.FileReconciler.CleanupExpiredWorkerUploads(reconciliationContext, cfg.Files.Bucket, cfg.Files.ReconciliationBatchSize)
					_, decodeErr := i.FileReconciler.CleanupExpiredCaptureDecodeUploads(reconciliationContext, cfg.Files.Bucket, cfg.Files.ReconciliationBatchSize)
					_, registrationErr := i.FileReconciler.CleanupExpiredRegistrationUploads(reconciliationContext, cfg.Files.Bucket, cfg.Files.ReconciliationBatchSize)
					if err := errors.Join(qualityErr, decodeErr, registrationErr); err != nil &&
						reconciliationContext.Err() == nil {
						i.Logger.Error(context.Background(), "worker upload cleanup failed", map[string]any{
							"event": "worker_upload_cleanup_failed", "error": err.Error(),
						})
					}
				}
				run, err := i.FileReconciler.Run(reconciliationContext, files.ReconciliationOptions{
					Bucket: cfg.Files.Bucket, BatchSize: cfg.Files.ReconciliationBatchSize,
					ObjectScanLimit: cfg.Files.ReconciliationObjectLimit,
					StaleAfter:      cfg.Files.ReconciliationStaleAfter, Repair: false,
				})
				if errors.Is(err, files.ErrReconciliationBusy) || reconciliationContext.Err() != nil {
					continue
				}
				if err != nil {
					i.Logger.Error(context.Background(), "file reconciliation report failed", map[string]any{
						"event": "file_reconciliation_failed", "error": err.Error(),
					})
				} else if run.FindingCount > 0 {
					i.Logger.Warn(context.Background(), "file reconciliation findings detected", map[string]any{
						"event": "file_reconciliation_findings", "run_id": run.ID,
						"finding_count": run.FindingCount, "scanned_assets": run.ScannedAssets,
					})
				}
			}
		}
	})
}

// 投递器只向本地日志发送摘要。停用后此实例不再领取事件，历史及新写入由数据库保留。
// 启用时，进程关闭先取消投递，再等待当前一轮退出。
func (i *Infrastructure) startOutboxDispatcher(workers *backgroundWorkers) {
	if i.Config.DisableOutboxLogDispatch {
		return
	}
	dispatcher := outbox.NewDispatcher(
		outbox.NewPostgresStore(i.DB),
		outbox.NewLogPublisher(i.Logger),
		// 投递确认按所有者匹配当前租约，同一时刻启动的副本也要生成各自的标识。
		outbox.Options{Owner: i.Config.Service.Name + "-" + uuid.NewString()},
	)
	workers.start("outbox_dispatch", func(dispatchContext context.Context) {
		dispatcher.Run(dispatchContext, func(err error) {
			i.Logger.Error(context.Background(), "transactional outbox dispatch failed", map[string]any{
				"event": "outbox_dispatch_failed", "error": err.Error(),
			})
		})
	})
}

// projection 刷新是独立维护任务，使用租约避免多实例重复处理；停机时在关闭数据库前取消并等待循环。
func (i *Infrastructure) startProcessingProjector(workers *backgroundWorkers) {
	projector := processing.NewProjector(
		processing.NewPostgresStore(i.DB),
		processing.ProjectorOptions{
			Owner:    i.Config.Service.Name + "-processing-" + uuid.NewString(),
			LeaseTTL: 5 * time.Minute,
		},
	)
	workers.start("processing_projection", func(projectContext context.Context) {
		projector.Run(projectContext, func(err error) {
			i.Logger.Error(context.Background(), "processing projection refresh failed", map[string]any{
				"event": "processing_projection_failed", "error": err.Error(),
			})
		})
	})
}

// 解析任务在维护上下文中消费持久化队列；失败日志保留导入、运行、代次和租约信息，便于区分过期回调与真实失败。
func (i *Infrastructure) startPaperParseExecutor(workers *backgroundWorkers, executor *paper.ParseTaskExecutor, concurrency int) {
	workers.start("paper_parse", func(parseContext context.Context) {
		reportError := func(err error) {
			fields := map[string]any{"event": "paper_parse_failed", "error": err.Error(), "error_code": "paper_parse_failed"}
			var executionErr *paper.ParseExecutionError
			if errors.As(err, &executionErr) {
				fields["import_id"] = executionErr.ImportID
				fields["run_id"] = executionErr.RunID
				fields["generation"] = executionErr.Generation
				fields["task_id"] = executionErr.TaskID
				fields["attempt"] = executionErr.Attempt
				fields["error_code"] = executionErr.ErrorCode
				fields["lease_validation"] = executionErr.LeaseValidation
			}
			i.Logger.Error(context.Background(), "durable paper parse failed", fields)
		}
		if err := executor.Run(parseContext, concurrency, reportError); err != nil {
			reportError(err)
		}
	})
}

// 建议任务与 HTTP 请求分离，停机时等待执行者保存中断状态。
func (i *Infrastructure) startRubricDraftJobs(workers *backgroundWorkers, jobs *paper.RubricDraftJobs) {
	if jobs == nil {
		return
	}
	workers.start("rubric_draft", func(ctx context.Context) {
		jobs.Run(ctx, func(err error) {
			i.Logger.Error(context.Background(), "rubric draft task failed", map[string]any{"event": "rubric_draft_task_failed", "error": err.Error()})
		})
	})
}

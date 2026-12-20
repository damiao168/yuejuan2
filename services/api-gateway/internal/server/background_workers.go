package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/exportjob"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/safego"
)

// BackgroundWorker 持有后台循环及其数据库连接。独立进程不创建业务路由。
type BackgroundWorker struct {
	infra   *Infrastructure
	workers *backgroundWorkers
}

// NewBackgroundWorker 先校验数据库结构并装配与网关共用的领域服务，再启动后台循环。
func NewBackgroundWorker(ctx context.Context, cfg config.Config, logg *logger.Logger, paperParseConcurrency int) (*BackgroundWorker, error) {
	if cfg.EnableEmbeddedWorkers {
		return nil, errors.New("standalone and embedded background workers cannot be enabled together")
	}
	infra, err := newInfrastructure(ctx, cfg, logg, false)
	if err != nil {
		return nil, err
	}
	modules, err := NewPostgresApplicationModules(infra)
	if err != nil {
		infra.Close()
		return nil, err
	}
	workers, err := infra.startBackgroundWorkers(ctx, modules, paperParseConcurrency)
	if err != nil {
		infra.Close()
		return nil, err
	}
	return &BackgroundWorker{infra: infra, workers: workers}, nil
}

// Failure 在循环意外退出时通知进程。已领取的任务继续按原租约恢复。
func (w *BackgroundWorker) Failure() <-chan error { return w.workers.group.Failure() }

func (w *BackgroundWorker) MetricsHandler() http.Handler { return NewMetricsHandler(w.infra.Metrics) }

// ReportBackgroundPanic 把独立指标监听的异常记录到本进程的日志和指标。
func (w *BackgroundWorker) ReportBackgroundPanic(ctx context.Context, name, stack string) {
	w.infra.reportBackgroundPanic(ctx, name, stack)
}

// Close 先停止领取并等待已取消的循环退出，再释放数据库资源。
// 超时由进程退出回收连接，避免用关闭连接池阻塞停机或与仍在执行的循环竞争。
func (w *BackgroundWorker) Close() error {
	if err := w.workers.stop(w.infra.Config.Service.ShutdownTimeout); err != nil {
		return err
	}
	w.infra.Close()
	return nil
}

type backgroundWorkers struct {
	group *safego.Group
	loops []backgroundLoop
}

type backgroundLoop struct {
	name string
	run  func(context.Context)
}

func (i *Infrastructure) startBackgroundWorkers(ctx context.Context, modules ApplicationModules, paperParseConcurrency int) (*backgroundWorkers, error) {
	if i.Config.WorkerAttemptRetentionEnabled && (i.Config.EnableEmbeddedWorkers || !i.Config.Postgres.TenantRLSEnabled || i.MaintenanceDB == nil) {
		return nil, errors.New("worker attempt retention requires a standalone Worker with PostgreSQL tenant RLS and a maintenance pool")
	}
	executor, err := paper.NewParseTaskExecutor(modules.Exam.PaperImportService, modules.Capture.WorkerRuntimeStore, i.Config.AIService.Timeout)
	if err != nil {
		return nil, err
	}
	var exportProcessor *exportjob.Processor
	var printProcessor *exportjob.Processor
	var exportExpiration *exportjob.ExpirationSweep
	if modules.AuditExports != nil {
		exportStore := exportjob.NewPostgresStore(i.DB)
		exportProcessor, err = exportjob.NewProcessor(exportStore, i.ObjectStore, i.Config.Files.Bucket, "", modules.renderPrivateExport)
		if err != nil {
			return nil, err
		}
		exportProcessor.WithPanicReporter(i.reportBackgroundPanic)
		if storage, ok := i.ObjectStore.(exportjob.ExpirationStorage); ok {
			exportExpiration, err = exportjob.NewExpirationSweep(exportStore, storage, i.Config.Files.Bucket)
			if err != nil {
				return nil, err
			}
		}
	}
	if modules.PrintPackages != nil {
		printProcessor, err = exportjob.NewProcessor(modules.PrintPackages.jobs, i.ObjectStore, i.Config.Files.Bucket, "", modules.PrintPackages.render)
		if err != nil {
			return nil, err
		}
		printProcessor.WithPanicReporter(i.reportBackgroundPanic)
	}
	w := &backgroundWorkers{}
	i.startFileReconciliation(w)
	i.startCaptureUploadCleanup(w)
	i.startOutboxDispatcher(w)
	i.startProcessingProjector(w)
	i.startIdempotencyCleanup(w)
	i.startWechatChallengeCleanup(w)
	i.startPaperParseExecutor(w, executor.WithPanicReporter(i.reportBackgroundPanic), paperParseConcurrency)
	i.startRubricDraftJobs(w, modules.Exam.RubricDraftJobs)
	i.startScoringCoordinator(w, modules.Grading.ScoringCoordinator)
	i.startWorkerExhaustionRecovery(w)
	i.startWorkerAttemptRetention(w)
	// 仅在独立进程启用 AI 阅卷时领取主观题任务，避免停用模型时消耗队列尝试次数。
	if i.Config.AIService.Enabled && !i.Config.EnableEmbeddedWorkers {
		queue, err := modules.Grading.SubjectiveHandler.NewWorkerQueue(i.Config.AIService.Timeout)
		if err != nil {
			return nil, err
		}
		queue.WithPanicReporter(i.reportBackgroundPanic)
		w.start("subjective_grading", func(ctx context.Context) {
			queue.Run(ctx, func(err error) {
				i.Logger.Error(ctx, "subjective grading worker failed", map[string]any{"event": "subjective_grading_worker_failed", "error": err.Error()})
			})
		})
	}
	if exportProcessor != nil {
		i.startPrivateExportProcessor(w, "private_export", exportProcessor)
	}
	if printProcessor != nil {
		i.startPrivateExportProcessor(w, "print_package", printProcessor)
	}
	if exportExpiration != nil {
		i.startExportExpiration(w, exportExpiration)
	}
	// 扫描可跨租户，领域执行器按来源记录的租户切换上下文执行读写。
	w.launch(db.WithTenantMaintenance(ctx), i.reportBackgroundPanic)
	return w, nil
}

// start 先登记本进程启用的循环，装配完成后统一启动。
func (w *backgroundWorkers) start(name string, run func(context.Context)) {
	w.loops = append(w.loops, backgroundLoop{name: name, run: run})
}

func (w *backgroundWorkers) launch(ctx context.Context, report safego.Reporter) {
	// 常驻循环直到取消才释放名额。每个启用的循环各占一个名额，避免后启动的循环一直等待。
	w.group = safego.NewGroup(ctx, report, len(w.loops))
	for _, loop := range w.loops {
		if !w.group.TryGo(loop.name, func(ctx context.Context) error {
			loop.run(ctx)
			return errors.New("loop stopped unexpectedly")
		}) {
			// 名额与登记数相同，且尚未开始等待。拒绝启动说明父上下文已取消。
			break
		}
	}
	w.loops = nil
}

func (w *backgroundWorkers) stop(timeout time.Duration) error {
	// 所有循环同时收到取消信号，每个循环共用同一个等候期限。
	w.group.Cancel()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := w.group.Wait(ctx); err != nil {
		return fmt.Errorf("stop background loops: %w", err)
	}
	return nil
}

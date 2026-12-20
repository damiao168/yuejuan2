package server

import (
	"context"
	"io"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/exportjob"
	"github.com/google/uuid"
)

// 私有审计、报表和教师成绩表共用一个消费者，领取后按数据库中的类型分流。
func (m ApplicationModules) renderPrivateExport(ctx context.Context, job exportjob.Job, out io.Writer) (int64, error) {
	switch job.Kind {
	case exportjob.KindAudit:
		return m.AuditExports.render(ctx, job, out)
	case exportjob.KindExamReport:
		return m.ReportExports.render(ctx, job, out)
	case exportjob.KindFormalScoreWorkbook:
		return m.FormalScoreExports.render(ctx, job, out)
	default:
		return 0, exportjob.ErrInvalidInput
	}
}

func (i *Infrastructure) startPrivateExportProcessor(workers *backgroundWorkers, name string, processor *exportjob.Processor) {
	workerID := name + "-" + uuid.NewString()
	workers.start(name, func(ctx context.Context) {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for ctx.Err() == nil {
			ran, err := processor.RunOnce(ctx, workerID)
			if err == nil && ran {
				continue
			}
			if err != nil && ctx.Err() == nil {
				i.Logger.Warn(ctx, "private export execution failed", map[string]any{"event": "private_export_execution_failed", "worker": name})
			}
			// 队列为空或依赖失败时等待。租约和重试记录由作业仓储持有，可在进程退出后接管。
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
}

func (i *Infrastructure) startExportExpiration(workers *backgroundWorkers, sweep *exportjob.ExpirationSweep) {
	workers.start("private_export_expiration", func(ctx context.Context) {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// 清理失败不会影响作业的逻辑过期，下一轮继续扫描私有前缀。
				batch, cancel := context.WithTimeout(ctx, 30*time.Second)
				removed, err := sweep.RunOnce(batch)
				cancel()
				if err != nil && ctx.Err() == nil {
					i.Logger.Warn(ctx, "private export expiration sweep failed", map[string]any{
						"event": "private_export_expiration_failed", "removed": removed,
					})
				}
			}
		}
	})
}

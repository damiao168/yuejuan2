package exportjob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/safego"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

const (
	exportLeaseSeconds = 120
	exportHeartbeat    = 30 * time.Second
	maxExportBytes     = 256 << 20
)

// ErrArtifactTooLarge 表示单个导出超过磁盘及对象的大小限制，缩小范围后可重试。
var ErrArtifactTooLarge = errors.New("export artifact exceeds size limit")

// RenderArtifact 从已保存的作业输入生成产物，返回 CSV 数据行数或 PDF 页数。
type RenderArtifact func(context.Context, Job, io.Writer) (int64, error)

type executionStore interface {
	Claim(context.Context, string, int) (*Lease, error)
	Renew(context.Context, Lease, int) error
	Complete(context.Context, Lease, Artifact) error
	Fail(context.Context, Lease, bool) error
}

type artifactStorage interface {
	Put(context.Context, string, string, io.Reader, int64, string) error
	Remove(context.Context, string, string) error
}

// Processor 一次执行一个导出，生成完成后才上传并提交元数据。
type Processor struct {
	store       executionStore
	storage     artifactStorage
	render      RenderArtifact
	bucket      string
	tempDir     string
	limit       int64
	reportPanic safego.Reporter
}

// NewProcessor 使用已有私有桶；空临时目录使用系统默认目录。
func NewProcessor(store executionStore, storage artifactStorage, bucket, tempDir string, render RenderArtifact) (*Processor, error) {
	if store == nil || storage == nil || render == nil || len(strings.TrimSpace(bucket)) == 0 || len(bucket) > 63 {
		return nil, ErrInvalidInput
	}
	return &Processor{store: store, storage: storage, render: render, bucket: bucket, tempDir: tempDir, limit: maxExportBytes}, nil
}

func (p *Processor) WithPanicReporter(report safego.Reporter) *Processor {
	p.reportPanic = report
	return p
}

// RunOnce 领取并处理一个作业。取消进程时留给租约接管，避免关机把可恢复作业标为失败。
func (p *Processor) RunOnce(ctx context.Context, worker string) (bool, error) {
	lease, err := p.store.Claim(ctx, worker, exportLeaseSeconds)
	if err != nil || lease == nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	artifact, err := p.stage(ctx, *lease)
	if err != nil {
		if ctx.Err() != nil || leaseLost(err) {
			return true, err
		}
		retry := !errors.Is(err, ErrArtifactTooLarge) && !errors.Is(err, ErrInvalidInput)
		return true, errors.Join(err, p.store.Fail(ctx, *lease, retry))
	}
	if err := ctx.Err(); err != nil {
		// 此时尚未尝试提交，取消时可以清理这次上传的对象。
		p.remove(ctx, lease.Job, artifact)
		return true, err
	}
	if err := p.store.Complete(ctx, *lease, artifact); err != nil {
		if leaseLost(err) {
			p.remove(ctx, lease.Job, artifact)
		}
		// 提交结果不明时保留对象。即使连接断开，元数据事务也可能已提交，
		// 后续只能用对象过期策略清理未发布的尝试。
		return true, err
	}
	return true, nil
}

func (p *Processor) stage(ctx context.Context, lease Lease) (Artifact, error) {
	if err := p.store.Renew(ctx, lease, exportLeaseSeconds); err != nil {
		return Artifact{}, err
	}
	stageCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	heartbeatDone := safego.Go(stageCtx, p.reportPanic, "export_heartbeat", func(ctx context.Context) error {
		ticker := time.NewTicker(exportHeartbeat)
		defer ticker.Stop()
		return p.renewWhileStaging(ctx, lease, ticker.C)
	}, func(err error) {
		if err != nil {
			stop(err)
		}
	})
	var artifact Artifact
	err := safego.Run(stageCtx, p.reportPanic, "export_render", func() error {
		var err error
		artifact, err = p.renderAndUpload(stageCtx, lease.Job)
		return err
	})
	stop(nil)
	if renewalErr := <-heartbeatDone; renewalErr != nil {
		if artifact.FileID != "" {
			p.remove(ctx, lease.Job, artifact)
		}
		return Artifact{}, renewalErr
	}
	return artifact, err
}

// 续租在独立协程执行。故障交回调用者，由当前尝试停止输出并按通常的租约规则结算。
func (p *Processor) renewWhileStaging(ctx context.Context, lease Lease, ticks <-chan time.Time) error {
	return safego.Run(ctx, p.reportPanic, "export_heartbeat", func() error {
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticks:
				if err := p.store.Renew(ctx, lease, exportLeaseSeconds); err != nil {
					if ctx.Err() != nil {
						return nil
					}
					return err
				}
			}
		}
	})
}

func (p *Processor) renderAndUpload(ctx context.Context, job Job) (Artifact, error) {
	extension, contentType := job.artifactFormat()
	if extension == "" {
		return Artifact{}, ErrInvalidInput
	}
	// 临时文件只保留一份产物，上传前已知长度和摘要，重试另用对象键。
	file, err := os.CreateTemp(p.tempDir, "edugrade-export-*"+extension)
	if err != nil {
		return Artifact{}, err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	digest := sha256.New()
	output := &limitedExportWriter{ctx: ctx, out: io.MultiWriter(file, digest), remaining: p.limit}
	count, err := p.render(ctx, job, output)
	if err != nil {
		return Artifact{}, err
	}
	if output.err != nil {
		return Artifact{}, output.err
	}
	if count < 0 || job.Kind == KindPrintPackage && count == 0 || output.remaining == p.limit {
		return Artifact{}, ErrInvalidInput
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return Artifact{}, err
	}
	artifact := Artifact{FileID: uuid.NewString(), StorageBucket: p.bucket, SizeBytes: p.limit - output.remaining,
		SHA256: hex.EncodeToString(digest.Sum(nil)), RowCount: count}
	if err := p.storage.Put(ctx, p.bucket, job.ArtifactObjectKey(artifact.FileID), file, artifact.SizeBytes, contentType); err != nil {
		p.remove(ctx, job, artifact)
		return Artifact{}, err
	}
	return artifact, nil
}

func (p *Processor) remove(ctx context.Context, job Job, artifact Artifact) {
	// 对象由当前尝试独占，清理失败时留给同一导出前缀的过期回收。
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = p.storage.Remove(cleanup, artifact.StorageBucket, job.ArtifactObjectKey(artifact.FileID))
}

func leaseLost(err error) bool {
	return errors.Is(err, workerruntime.ErrLeaseExpired) || errors.Is(err, workerruntime.ErrLeaseMismatch)
}

type limitedExportWriter struct {
	ctx       context.Context
	out       io.Writer
	remaining int64
	err       error
}

func (w *limitedExportWriter) Write(data []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	if err := context.Cause(w.ctx); err != nil {
		w.err = err
		return 0, err
	}
	if int64(len(data)) > w.remaining {
		w.err = ErrArtifactTooLarge
		return 0, w.err
	}
	n, err := w.out.Write(data)
	w.remaining -= int64(n)
	w.err = err
	return n, err
}

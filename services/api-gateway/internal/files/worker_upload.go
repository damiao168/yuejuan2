package files

import (
	"context"
	"time"
)

// WorkerUploadLease 来源于已经授权的 Worker Runtime 任务。存储层在写入前重新锁定任务和来源。
type WorkerUploadLease struct {
	TenantID, RunID, TaskID, Token, WorkerInstanceID, ActorID string
	AttemptNo                                                 int
}

type WorkerUploadInput struct {
	Bucket, SHA256, ContentType string
	SizeBytes                   int64
}

// WorkerUploadIntent 在对象校验前只提供私有存储坐标。Asset 非空表示可重放的已提交资产。
type WorkerUploadIntent struct {
	ID, Bucket, Key, ContentType, SHA256 string
	SizeBytes                            int64
	ExpiresAt                            time.Time
	Asset                                *FileAsset
}

// WorkerUploadStore 只执行短数据库事务。对象签名和完整摘要校验由调用方在事务外执行。
type WorkerUploadStore interface {
	PrepareWorkerUpload(context.Context, WorkerUploadLease, WorkerUploadInput) (WorkerUploadIntent, error)
	GetWorkerUpload(context.Context, WorkerUploadLease, string) (WorkerUploadIntent, error)
	CommitWorkerUpload(context.Context, WorkerUploadLease, string) (FileAsset, error)
}

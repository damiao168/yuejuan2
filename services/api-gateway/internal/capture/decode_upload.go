package capture

import (
	"context"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/files"
)

// DecodeUploadLease 由网关授权的任务提供。数据库事务重新核对批次、文件和活动尝试。
type DecodeUploadLease struct {
	TenantID, FileID, TaskID, Token, InstanceID string
	AttemptNo                                   int
}

type DecodeUploadInput struct {
	Bucket, SHA256             string
	SizeBytes                  int64
	SourceIndex, Width, Height int
}

// DecodeUploadIntent 的 Asset 仅提供对象坐标。整份解码结果提交前没有可下载的文件资产。
type DecodeUploadIntent struct {
	Asset     files.FileAsset
	ExpiresAt time.Time
	Verified  bool
}

// DecodeUploadStore 将远端对象核验夹在两个短事务之间。VerifyDecodeUpload 仅由已核验对象的调用方执行。
type DecodeUploadStore interface {
	PrepareDecodeUpload(context.Context, DecodeUploadLease, DecodeUploadInput) (DecodeUploadIntent, error)
	ReadDecodeUpload(context.Context, DecodeUploadLease, string) (DecodeUploadIntent, error)
	VerifyDecodeUpload(context.Context, DecodeUploadLease, string) (DecodeUploadIntent, error)
}

package files

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/minio/minio-go/v7"
)

// WorkerUploadStorage 只对数据库分配的单个对象签名。租约和文件归属由调用方校验。
type WorkerUploadStorage interface {
	SupportsWorkerDirectUpload() bool
	PresignWorkerUpload(context.Context, FileAsset, time.Time) (SignedWorkerUpload, error)
	VerifyWorkerUpload(context.Context, FileAsset) (bool, error)
}

type SignedWorkerUpload struct {
	URL       string
	Headers   map[string]string
	ExpiresAt time.Time
}

// SupportsWorkerDirectUpload 要求网关能以可信 TLS 校验 MinIO 的完整对象摘要。
func (s *MinIOObjectStorage) SupportsWorkerDirectUpload() bool { return s.privateHTTPS() }

// PresignWorkerUpload 签入完整摘要、长度、类型和不可覆盖条件，重放不能替换已经验证的对象。
func (s *MinIOObjectStorage) PresignWorkerUpload(ctx context.Context, asset FileAsset, deadline time.Time) (SignedWorkerUpload, error) {
	checksum, err := workerUploadChecksum(asset)
	if err != nil || !s.SupportsWorkerDirectUpload() {
		return SignedWorkerUpload{}, ErrInvalidFile
	}
	headers := map[string]string{
		"Content-Type": asset.ContentType, "Content-Length": strconv.FormatInt(asset.SizeBytes, 10),
		"If-None-Match": "*", minio.ChecksumSHA256.Key(): checksum,
	}
	signedHeaders := make(http.Header, len(headers))
	for name, value := range headers {
		signedHeaders.Set(name, value)
	}
	if limit := time.Now().Add(workerDownloadTicketTTL); limit.Before(deadline) {
		deadline = limit
	}
	signed, expires, err := s.presignObjectURL(deadline, func(ttl time.Duration) (*url.URL, error) {
		return s.client.PresignHeader(ctx, http.MethodPut, asset.StorageBucket, asset.StorageKey, ttl, nil, signedHeaders)
	})
	if err != nil {
		return SignedWorkerUpload{}, err
	}
	return SignedWorkerUpload{URL: signed, Headers: headers, ExpiresAt: expires.UTC()}, nil
}

// VerifyWorkerUpload 只认可存储经 TLS 返回的整件 SHA-256。历史对象的 GET 回读兼容不用于提交直传。
func (s *MinIOObjectStorage) VerifyWorkerUpload(ctx context.Context, asset FileAsset) (bool, error) {
	checksum, err := workerUploadChecksum(asset)
	if err != nil || !s.SupportsWorkerDirectUpload() {
		return false, ErrInvalidFile
	}
	info, err := s.client.StatObject(ctx, asset.StorageBucket, asset.StorageKey, minio.StatObjectOptions{Checksum: true})
	if err != nil {
		switch minio.ToErrorResponse(err).Code {
		case "NoSuchKey", "NoSuchObject", "NotFound":
			return false, nil
		default:
			return false, ErrStorageFailure
		}
	}
	return info.Size == asset.SizeBytes && info.ContentType == asset.ContentType && info.ChecksumSHA256 == checksum &&
		(info.ChecksumMode == "" || info.ChecksumMode == "FULL_OBJECT"), nil
}

func workerUploadChecksum(asset FileAsset) (string, error) {
	if asset.SizeBytes <= 0 || asset.SizeBytes > maxSinglePutBytes || asset.StorageBucket == "" || asset.StorageKey == "" || asset.ContentType == "" {
		return "", ErrInvalidFile
	}
	digest, err := hex.DecodeString(asset.HashSHA256)
	if err != nil || len(digest) != sha256.Size {
		return "", ErrInvalidFile
	}
	return base64.StdEncoding.EncodeToString(digest), nil
}

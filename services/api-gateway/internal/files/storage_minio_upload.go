package files

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/minio/minio-go/v7"
)

const maxSinglePutBytes int64 = 5 * 1024 * 1024 * 1024 // S3 单次 PUT 上限

var errUploadVerification = errors.New("stored upload could not be verified")

// VerifyExistingUpload 用资产记录中的固定键确认一次结果不明的写入。只有受验证的 TLS 才能采信 HEAD 摘要。
// 缺对象或内容不符时返回 false，权限及网络错误由调用方保留为可重试故障。
func (s *MinIOObjectStorage) VerifyExistingUpload(ctx context.Context, asset FileAsset) (bool, error) {
	if !s.trustedResponse || asset.SizeBytes <= 0 || asset.SizeBytes > maxSinglePutBytes {
		return false, nil
	}
	digest, err := hex.DecodeString(asset.HashSHA256)
	if err != nil || len(digest) != sha256.Size {
		return false, ErrInvalidFile
	}
	input := CreateAssetInput{StorageBucket: asset.StorageBucket, StorageKey: asset.StorageKey, SizeBytes: asset.SizeBytes}
	matches, _, err := s.checkUploadedObject(ctx, input, base64.StdEncoding.EncodeToString(digest), "")
	switch minio.ToErrorResponse(err).Code {
	case "NoSuchKey", "NoSuchObject", "NotFound":
		return false, nil
	default:
		return matches, err
	}
}

// putVerifiedUpload 接收网关算出的完整文件摘要。MinIO 原子执行写入条件；
// 只有经 TLS 读取的对象大小和完整 SHA-256 一致，或回读验证通过，才允许激活资产。
func (s *MinIOObjectStorage) putVerifiedUpload(ctx context.Context, input CreateAssetInput, body io.ReadSeeker, retry bool) error {
	digest, err := hex.DecodeString(input.HashSHA256)
	if err != nil || len(digest) != sha256.Size || input.SizeBytes <= 0 || input.SizeBytes > maxSinglePutBytes {
		return ErrInvalidFile
	}
	checksum := base64.StdEncoding.EncodeToString(digest)
	opts := minio.PutObjectOptions{
		ContentType:          input.ContentType,
		DisableContentSha256: true,
		UserMetadata:         map[string]string{minio.ChecksumSHA256.Key(): checksum},
	}
	createOpts := opts
	createOpts.SetMatchETagExcept("*")
	core := minio.Core{Client: s.client}
	receipt, err := core.PutObject(ctx, input.StorageBucket, input.StorageKey, body, input.SizeBytes, "", input.HashSHA256, createOpts)
	if err != nil && (!retry || minio.ToErrorResponse(err).Code != "PreconditionFailed") {
		if minio.ToErrorResponse(err).Code == "NoSuchBucket" {
			return fmt.Errorf("%w: %w", ErrBucketMissing, err)
		}
		return err
	}

	matches, etag, checkErr := s.checkUploadedObject(ctx, input, checksum, receipt.ETag)
	if checkErr != nil {
		return fmt.Errorf("%w: %w", errUploadVerification, checkErr)
	}
	if matches {
		return nil
	}
	if err == nil || etag == "" {
		return errUploadVerification
	}
	// 旧的待上传或失败记录可能留下损坏对象。仅替换刚确认损坏的版本；
	// 并发请求已写入正确内容时，条件失败，重试可验证并复用该对象。
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return err
	}
	opts.SetMatchETag(etag)
	receipt, err = core.PutObject(ctx, input.StorageBucket, input.StorageKey, body, input.SizeBytes, "", input.HashSHA256, opts)
	if err != nil {
		return err
	}
	matches, _, err = s.checkUploadedObject(ctx, input, checksum, receipt.ETag)
	if err != nil {
		return fmt.Errorf("%w: %w", errUploadVerification, err)
	}
	if !matches {
		return errUploadVerification
	}
	return nil
}

func (s *MinIOObjectStorage) checkUploadedObject(ctx context.Context, input CreateAssetInput, checksum, etag string) (bool, string, error) {
	opts := minio.StatObjectOptions{Checksum: true}
	if etag != "" {
		_ = opts.SetMatchETag(etag)
	}
	info, err := s.client.StatObject(ctx, input.StorageBucket, input.StorageKey, opts)
	if minio.ToErrorResponse(err).StatusCode == http.StatusNotImplemented {
		// 仅在存储明确不支持校验和查询时退回普通 HEAD；权限或网络错误不能被当成旧对象兼容问题。
		opts.Checksum = false
		info, err = s.client.StatObject(ctx, input.StorageBucket, input.StorageKey, opts)
	}
	if err != nil || info.Size != input.SizeBytes {
		return false, info.ETag, err
	}
	if digest, err := base64.StdEncoding.DecodeString(info.ChecksumSHA256); err == nil && len(digest) == sha256.Size && (info.ChecksumMode == "" || info.ChecksumMode == "FULL_OBJECT") {
		return info.ChecksumSHA256 == checksum, info.ETag, nil
	}
	// 历史对象可能没有 SHA-256；分片合成或未知模式不能当作整文件摘要，须回读同一 ETag 验证。
	opts.Checksum = false
	if info.ETag != "" {
		_ = opts.SetMatchETag(info.ETag)
	}
	core := minio.Core{Client: s.client}
	stored, _, _, err := core.GetObject(ctx, input.StorageBucket, input.StorageKey, opts)
	if err != nil {
		return false, "", err
	}
	defer stored.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(stored, input.SizeBytes+1))
	return size == input.SizeBytes && base64.StdEncoding.EncodeToString(hash.Sum(nil)) == checksum, info.ETag, err
}

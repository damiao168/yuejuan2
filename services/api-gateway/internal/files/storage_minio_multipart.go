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
	"strings"

	"github.com/minio/minio-go/v7"
)

const (
	minMultipartPartBytes = 5 * 1024 * 1024
	maxMultipartPartBytes = 5 * 1024 * 1024 * 1024
	maxMultipartParts     = 10000
)

var (
	// ErrMultipartUploadMissing 也可能表示上一次完成已成功，但客户端没有收到结果。
	ErrMultipartUploadMissing = errors.New("multipart upload does not exist")
	// ErrMultipartTargetExists 表示条件合并拒绝覆盖已有对象。
	ErrMultipartTargetExists = errors.New("multipart target already exists")
)

// MultipartUploadRef 绑定同一个桶、对象键和 S3 上传 ID。调用方须从已鉴权的会话读取这三项。
type MultipartUploadRef struct {
	Bucket string
	Key    string
	ID     string
}

// MultipartPartReceipt 记录一个已收到存储确认的分片。SHA256 使用十六进制表示。
type MultipartPartReceipt struct {
	Number    int
	SizeBytes int64
	ETag      string
	SHA256    string
}

// MultipartCommit 是存储的合并回执。整个文件的 SHA-256 和类型仍由业务层验证。
type MultipartCommit struct {
	ETag      string
	VersionID string
}

// SupportsCaptureMultipart 仅在经过 TLS 校验的存储连接上启用采集续传。
func (s *MinIOObjectStorage) SupportsCaptureMultipart() bool {
	return s.trustedResponse && s.client.EndpointURL().Scheme == "https"
}

// BeginMultipart 在已部署的私有桶中申请上传 ID。调用方为该会话保留独立的对象键，并保存回执或显式中止。
func (s *MinIOObjectStorage) BeginMultipart(ctx context.Context, bucket, key, contentType string) (MultipartUploadRef, error) {
	core := minio.Core{Client: s.client}
	id, err := core.NewMultipartUpload(ctx, bucket, key, minio.PutObjectOptions{
		ContentType: contentType,
		UserMetadata: map[string]string{
			"x-amz-checksum-algorithm": "SHA256",
			"x-amz-checksum-type":      "COMPOSITE",
		},
	})
	if err != nil {
		return MultipartUploadRef{}, multipartStorageError(err)
	}
	if strings.TrimSpace(id) == "" {
		return MultipartUploadRef{}, errors.New("missing multipart upload ID in storage response")
	}
	return MultipartUploadRef{Bucket: bucket, Key: key, ID: id}, nil
}

// PutMultipartPart 直接传输一个分片。S3 允许同一个编号被替换，调用方须在确认偏移前协调并发和重试。
func (s *MinIOObjectStorage) PutMultipartPart(ctx context.Context, upload MultipartUploadRef, number int, body io.Reader, size int64, sha256Hex string) (MultipartPartReceipt, error) {
	if strings.TrimSpace(upload.ID) == "" || number < 1 || number > maxMultipartParts || body == nil || size <= 0 || size > maxMultipartPartBytes {
		return MultipartPartReceipt{}, errors.New("invalid multipart part input")
	}
	checksum, err := multipartChecksum(sha256Hex)
	if err != nil {
		return MultipartPartReceipt{}, err
	}
	sha256Hex = strings.ToLower(sha256Hex)
	// 用固定长度和预计算摘要发送请求，避免 SDK 在 HTTP 链路改用流式签名而忽略该摘要。
	options := minio.PutObjectPartOptions{
		Sha256Hex:            sha256Hex,
		DisableContentSha256: true,
		CustomHeader: http.Header{
			minio.ChecksumSHA256.Key(): {checksum},
		},
	}
	core := minio.Core{Client: s.client}
	// 从读流的当前位置读取，不让 SDK 在重试时把底层文件回卷到开头。调用方负责重新打开分片并重试。
	part, err := core.PutObjectPart(ctx, upload.Bucket, upload.Key, upload.ID, number, io.LimitReader(body, size), size, options)
	if err != nil {
		return MultipartPartReceipt{}, multipartStorageError(err)
	}
	if strings.TrimSpace(part.ETag) == "" || part.ChecksumSHA256 != checksum {
		return MultipartPartReceipt{}, errors.New("invalid multipart part receipt from storage")
	}
	return MultipartPartReceipt{Number: number, SizeBytes: size, ETag: part.ETag, SHA256: sha256Hex}, nil
}

// CompleteMultipart 只合并调用方按序确认的分片。合并条件由 MinIO 原子执行，以免覆盖已有对象。
// 请求失败后，调用方须用持久化目的键核查是否已完成，再决定是否重试。
func (s *MinIOObjectStorage) CompleteMultipart(ctx context.Context, upload MultipartUploadRef, expectedSize int64, parts []MultipartPartReceipt) (MultipartCommit, error) {
	if strings.TrimSpace(upload.ID) == "" || len(parts) == 0 || len(parts) > maxMultipartParts {
		return MultipartCommit{}, errors.New("invalid multipart upload or part list")
	}
	complete := make([]minio.CompletePart, len(parts))
	var totalSize int64
	for i, part := range parts {
		if part.Number != i+1 || strings.TrimSpace(part.ETag) == "" || part.SizeBytes <= 0 || part.SizeBytes > maxMultipartPartBytes {
			return MultipartCommit{}, fmt.Errorf("invalid multipart receipt at index %d", i)
		}
		// S3 只允许末尾分片小于 5 MiB，现有 4 MiB 客户端分块不能直接逐片合并。
		if i < len(parts)-1 && part.SizeBytes < minMultipartPartBytes {
			return MultipartCommit{}, fmt.Errorf("multipart part %d below minimum size", part.Number)
		}
		checksum, err := multipartChecksum(part.SHA256)
		if err != nil {
			return MultipartCommit{}, err
		}
		complete[i] = minio.CompletePart{PartNumber: part.Number, ETag: part.ETag, ChecksumSHA256: checksum}
		totalSize += part.SizeBytes
	}
	if totalSize != expectedSize {
		return MultipartCommit{}, fmt.Errorf("multipart parts total %d bytes, expected %d", totalSize, expectedSize)
	}
	options := minio.PutObjectOptions{}
	options.SetMatchETagExcept("*")
	core := minio.Core{Client: s.client}
	info, err := core.CompleteMultipartUpload(ctx, upload.Bucket, upload.Key, upload.ID, complete, options)
	if err != nil {
		return MultipartCommit{}, multipartStorageError(err)
	}
	if info.Bucket != upload.Bucket || info.Key != upload.Key || strings.TrimSpace(info.ETag) == "" {
		return MultipartCommit{}, errors.New("invalid multipart commit receipt from storage")
	}
	return MultipartCommit{ETag: info.ETag, VersionID: info.VersionID}, nil
}

// AbortMultipart 只清理未合并的分片。重复中止已不存在的上传视为清理完成。
func (s *MinIOObjectStorage) AbortMultipart(ctx context.Context, upload MultipartUploadRef) error {
	if strings.TrimSpace(upload.ID) == "" {
		return errors.New("missing multipart upload ID")
	}
	core := minio.Core{Client: s.client}
	err := multipartStorageError(core.AbortMultipartUpload(ctx, upload.Bucket, upload.Key, upload.ID))
	if errors.Is(err, ErrMultipartUploadMissing) {
		return nil
	}
	return err
}

func multipartChecksum(value string) (string, error) {
	if len(value) != sha256.Size*2 {
		return "", errors.New("invalid multipart part SHA-256")
	}
	digest, err := hex.DecodeString(value)
	if err != nil {
		return "", errors.New("invalid multipart part SHA-256")
	}
	return base64.StdEncoding.EncodeToString(digest), nil
}

func multipartStorageError(err error) error {
	switch minio.ToErrorResponse(err).Code {
	case "NoSuchBucket":
		return fmt.Errorf("%w: %w", ErrBucketMissing, err)
	case "NoSuchUpload":
		return fmt.Errorf("%w: %w", ErrMultipartUploadMissing, err)
	case "PreconditionFailed":
		return fmt.Errorf("%w: %w", ErrMultipartTargetExists, err)
	default:
		return err
	}
}

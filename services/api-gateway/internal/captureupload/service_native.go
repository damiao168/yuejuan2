package captureupload

import (
	"context"
	"errors"
	"io"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/files"
)

// NativeMultipartChunkSize 与 S3 非末片的最小长度一致，既有会话仍用自己的协商值。
const NativeMultipartChunkSize int64 = 5 * 1024 * 1024

type nativeUploadStore interface {
	InitNative(context.Context, string, string, InitInput, int64, files.MultipartUploadRef) (Session, bool, error)
	BindNativeUpload(context.Context, string, string, string) (Session, error)
	ReserveNativePart(context.Context, string, string, int64, files.MultipartPartReceipt) (Session, bool, error)
	ConfirmNativePart(context.Context, string, string, int64, files.MultipartPartReceipt) (Session, error)
	NativeParts(context.Context, string, string, string) ([]files.MultipartPartReceipt, error)
}

type nativeMultipartStorage interface {
	MultipartAborter
	SupportsCaptureMultipart() bool
	BeginMultipart(context.Context, string, string, string) (files.MultipartUploadRef, error)
	PutMultipartPart(context.Context, files.MultipartUploadRef, int, io.Reader, int64, string) (files.MultipartPartReceipt, error)
	CompleteMultipart(context.Context, files.MultipartUploadRef, int64, []files.MultipartPartReceipt) (files.MultipartCommit, error)
}

// WithNativeMultipart 按配置选择新会话的存储。重放及恢复由数据库登记的存储方式决定。
func (s *Service) WithNativeMultipart(enabled bool) *Service {
	s.nativeEnabled = enabled
	return s
}

func (s *Service) initUploadSession(ctx context.Context, tenantID, actorID string, input InitInput) (Session, bool, error) {
	var session Session
	var existing bool
	var err error
	if s.nativeEnabled {
		store, ok := s.store.(nativeUploadStore)
		if !ok {
			return Session{}, false, ErrStorage
		}
		if objects, ok := s.objects.(nativeMultipartStorage); !ok || !objects.SupportsCaptureMultipart() {
			return Session{}, false, ErrStorage
		}
		objectKey, keyErr := files.BuildStorageKey(tenantID, input.SHA256, input.Filename)
		if keyErr != nil {
			return Session{}, false, errors.Join(ErrStorage, keyErr)
		}
		target := files.MultipartUploadRef{Bucket: s.fileConfig.Bucket, Key: objectKey}
		session, existing, err = store.InitNative(ctx, tenantID, actorID, input, NativeMultipartChunkSize, target)
	} else {
		session, existing, err = s.store.Init(ctx, tenantID, actorID, input, s.chunkSize)
	}
	if err != nil {
		return Session{}, false, err
	}
	if session.Status == "uploading" && session.Multipart.Key != "" && session.Multipart.ID == "" {
		session, err = s.ensureNativeUpload(ctx, session)
	}
	return session, existing, err
}

func (s *Service) ensureNativeUpload(ctx context.Context, session Session) (Session, error) {
	if session.Multipart.ID != "" {
		return session, nil
	}
	store, okStore := s.store.(nativeUploadStore)
	objects, okObjects := s.objects.(nativeMultipartStorage)
	if !okStore || !okObjects || !objects.SupportsCaptureMultipart() {
		return Session{}, ErrStorage
	}
	target := session.Multipart
	started, err := objects.BeginMultipart(ctx, target.Bucket, target.Key, session.ContentType)
	if err != nil || started.ID == "" || started.Bucket != target.Bucket || started.Key != target.Key {
		return Session{}, errors.Join(ErrStorage, err)
	}
	bound, err := store.BindNativeUpload(ctx, session.TenantID, session.ID, started.ID)
	if err != nil {
		// 提交回执不明确时，当前 ID 可能已经登记。留给重试和过期扫描处理。
		return Session{}, err
	}
	if bound.Multipart.ID != started.ID {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		_ = objects.AbortMultipart(cleanup, started)
	}
	return bound, nil
}

// AppendStagedNativeChunk 接收已核对摘要和长度的读流。先锁定分片身份，再在事务外向 MinIO 发送。
func (s *Service) AppendStagedNativeChunk(ctx context.Context, session Session, offset int64, partSHA256 string, size int64, src io.Reader) (Session, error) {
	if size <= 0 || offset < 0 || offset >= session.Size || partSHA256 == "" || src == nil ||
		session.ChunkSize != NativeMultipartChunkSize || offset%session.ChunkSize != 0 ||
		size != min(session.ChunkSize, session.Size-offset) {
		return Session{}, ErrInvalidInput
	}
	if session.Status == "completed" && offset < session.ConfirmedOffset {
		return session, nil
	}
	if session.Status != "uploading" {
		return Session{}, ErrConflict
	}
	store, okStore := s.store.(nativeUploadStore)
	objects, okObjects := s.objects.(nativeMultipartStorage)
	if !okStore || !okObjects || !objects.SupportsCaptureMultipart() {
		return Session{}, ErrStorage
	}
	session, err := s.ensureNativeUpload(ctx, session)
	if err != nil {
		return Session{}, err
	}
	part := files.MultipartPartReceipt{
		Number: int(offset/session.ChunkSize) + 1, SizeBytes: size, SHA256: partSHA256,
	}
	current, put, err := store.ReserveNativePart(ctx, session.TenantID, session.ID, offset, part)
	if err != nil || !put {
		return current, err
	}
	receipt, err := objects.PutMultipartPart(ctx, current.Multipart, part.Number, src, size, partSHA256)
	if err != nil {
		return Session{}, errors.Join(ErrStorage, err)
	}
	if receipt.Number != part.Number || receipt.SHA256 != part.SHA256 || receipt.SizeBytes != part.SizeBytes {
		return Session{}, ErrStorage
	}
	return store.ConfirmNativePart(ctx, session.TenantID, session.ID, offset, receipt)
}

package captureupload

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/files"
)

func (s *Service) completeNativeMultipart(ctx context.Context, actorID string, session Session) (Session, error) {
	store, hasStore := s.store.(nativeUploadStore)
	objects, hasStorage := s.objects.(nativeMultipartStorage)
	if !hasStore || !hasStorage || !objects.SupportsCaptureMultipart() {
		return Session{}, ErrStorage
	}
	ref := session.Multipart
	if ref.Bucket == "" || ref.ID == "" || !strings.HasPrefix(ref.Key, "tenant/"+session.TenantID+"/files/") ||
		session.ChunkSize != NativeMultipartChunkSize || session.Size <= 0 || session.Size > session.ChunkSize*10_000 {
		return Session{}, ErrConflict
	}
	parts, err := store.NativeParts(ctx, session.TenantID, session.ID, session.CompletionToken)
	if err != nil {
		return Session{}, err
	}
	remaining := session.Size
	for i, part := range parts {
		if remaining <= 0 || part.Number != i+1 || part.SizeBytes != min(session.ChunkSize, remaining) {
			return Session{}, ErrIncomplete
		}
		remaining -= part.SizeBytes
	}
	if remaining != 0 {
		return Session{}, ErrIncomplete
	}

	// 合并只会创建会话独占的对象。响应丢失时读取已登记的目的键；分片摘要不能代替完整摘要和类型检测。
	_, commitErr := objects.CompleteMultipart(ctx, ref, session.Size, parts)
	verifyErr := s.verifyNativeMultipartObject(ctx, session)
	var failureCode string
	switch {
	case errors.Is(verifyErr, ErrHashMismatch):
		failureCode = "final_hash_mismatch"
	case errors.Is(verifyErr, ErrUnsupportedType):
		failureCode = "content_type_mismatch"
	case verifyErr != nil:
		// 无法读取目标时保留位置与清单。下次可重新提交同一合并或核验已合并对象。
		_ = s.store.Resume(ctx, session.TenantID, session.ID, "multipart_object_verification_failed", session.CompletionToken)
		return Session{}, errors.Join(ErrStorage, commitErr, verifyErr)
	}
	// 对象回读可能与批次取消或新租约交错。用数据库时钟重新核对令牌；登记事务仍执行最终校验。
	if _, err := store.NativeParts(ctx, session.TenantID, session.ID, session.CompletionToken); err != nil {
		return Session{}, err
	}
	if failureCode != "" {
		if err := s.store.Fail(ctx, session.TenantID, session.ID, failureCode, session.CompletionToken); err != nil {
			return Session{}, err
		}
		return Session{}, verifyErr
	}
	asset, err := s.nativeMultipartAsset(ctx, actorID, session)
	if err != nil {
		_ = s.store.Resume(ctx, session.TenantID, session.ID, "asset_prepare_failed", session.CompletionToken)
		return Session{}, err
	}
	if asset.Lifecycle != files.LifecycleActive {
		asset, err = s.activateCompletionAsset(ctx, session, asset)
		if err != nil {
			return Session{}, err
		}
	}
	return s.registerAsset(ctx, actorID, session, asset)
}

func (s *Service) verifyNativeMultipartObject(ctx context.Context, session Session) error {
	body, err := s.objects.Get(ctx, session.Multipart.Bucket, session.Multipart.Key)
	if err != nil {
		return err
	}
	defer body.Close()

	// 最多读取预期长度加一个字节，并只保留文件类型检测需要的前 512 字节。
	digest := sha256.New()
	var sample bytes.Buffer
	limit := session.Size + 1
	first, err := io.Copy(io.MultiWriter(digest, &sample), io.LimitReader(body, min(limit, 512)))
	if err != nil {
		return err
	}
	rest, err := io.Copy(digest, io.LimitReader(body, limit-first))
	if err != nil {
		return err
	}
	if first+rest != session.Size || hex.EncodeToString(digest.Sum(nil)) != session.SHA256 {
		return ErrHashMismatch
	}
	contentType := files.SniffContentType(sample.Bytes())
	if _, err := files.ValidateFileType(session.OriginalName, session.ContentType, contentType, s.fileConfig.AllowedExtensions); err != nil {
		return ErrUnsupportedType
	}
	return nil
}

func (s *Service) nativeMultipartAsset(ctx context.Context, actorID string, session Session) (files.FileAsset, error) {
	const ownerType = "capture_batch"
	asset, found, err := s.fileStore.FindDuplicate(ctx, session.TenantID, ownerType, session.BatchID, session.SHA256)
	if err != nil {
		return files.FileAsset{}, err
	}
	if !found {
		asset, err = s.fileStore.CreatePending(ctx, files.CreateAssetInput{
			TenantID: session.TenantID, ExamID: session.ExamID, OwnerType: ownerType, OwnerID: session.BatchID,
			OriginalName: session.OriginalName, ContentType: session.ContentType, SizeBytes: session.Size, HashSHA256: session.SHA256,
			StorageBucket: session.Multipart.Bucket, StorageKey: session.Multipart.Key, Visibility: "private", UploadedBy: actorID,
		})
		if err != nil && !errors.Is(err, files.ErrDuplicateFile) {
			return files.FileAsset{}, err
		}
	}
	if asset.ID == "" || asset.TenantID != session.TenantID || asset.ExamID != session.ExamID ||
		asset.OwnerType != ownerType || asset.OwnerID != session.BatchID || asset.Visibility != "private" ||
		asset.SizeBytes != session.Size || asset.HashSHA256 != session.SHA256 || asset.ContentType != session.ContentType {
		return files.FileAsset{}, ErrConflict
	}
	if asset.Lifecycle == files.LifecycleActive {
		return asset, nil
	}
	// 核验只覆盖会话自己的目的键，不能据此激活另一上传遗留的待处理资产。
	if (asset.Lifecycle != files.LifecyclePendingUpload && asset.Lifecycle != files.LifecycleUploadFailed) ||
		asset.StorageBucket != session.Multipart.Bucket || asset.StorageKey != session.Multipart.Key {
		return files.FileAsset{}, ErrConflict
	}
	return asset, nil
}

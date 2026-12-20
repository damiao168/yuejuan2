package captureupload

import (
	"context"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/files"
)

// 生产文件存储在同一事务中核对上传租约和变更资产。内存夹具沿用普通生命周期操作。
type captureUploadAssetStore interface {
	ActivateCaptureUpload(ctx context.Context, tenantID, id string, revision int64, uploadID, token string) (files.FileAsset, error)
	MarkCaptureUploadFailed(ctx context.Context, tenantID, id string, revision int64, uploadID, token, detail string) (files.FileAsset, error)
}

var _ captureUploadAssetStore = (*files.PostgresStore)(nil)

func (s *Service) activateCompletionAsset(ctx context.Context, session Session, asset files.FileAsset) (files.FileAsset, error) {
	var updated files.FileAsset
	var err error
	if guarded, ok := s.fileStore.(captureUploadAssetStore); ok {
		updated, err = guarded.ActivateCaptureUpload(ctx, session.TenantID, asset.ID, asset.Revision, session.ID, session.CompletionToken)
	} else {
		updated, err = s.fileStore.Activate(ctx, session.TenantID, asset.ID, asset.Revision)
	}
	if err == nil {
		return updated, nil
	}
	if errors.Is(err, files.ErrCaptureUploadLeaseConflict) {
		return files.FileAsset{}, ErrConflict
	}
	_ = s.store.Resume(ctx, session.TenantID, session.ID, "asset_activate_failed", session.CompletionToken)
	return files.FileAsset{}, errors.Join(ErrStorage, err)
}

func (s *Service) markCompletionAssetFailed(ctx context.Context, session Session, asset files.FileAsset) error {
	const detail = "resumable_upload_object_put_failed"
	if guarded, ok := s.fileStore.(captureUploadAssetStore); ok {
		_, err := guarded.MarkCaptureUploadFailed(ctx, session.TenantID, asset.ID, asset.Revision, session.ID, session.CompletionToken, detail)
		if errors.Is(err, files.ErrCaptureUploadLeaseConflict) {
			return ErrConflict
		}
		return err
	}
	_, err := s.fileStore.MarkUploadFailed(ctx, session.TenantID, asset.ID, asset.Revision, detail)
	return err
}

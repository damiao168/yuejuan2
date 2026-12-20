package files

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/binaryresource"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

var ErrNotActive = errors.New("file is not active")

// DownloadReader 是复核任务获授权后使用的有限私有文件能力，仍强制检查文件自身的数据作用域。
type DownloadReader interface {
	ReadDownload(context.Context, auth.User, string) (binaryresource.Resource, error)
}

type DownloadService struct {
	store   Store
	objects ObjectStorage
}

func NewDownloadService(store Store, objects ObjectStorage) *DownloadService {
	return &DownloadService{store: store, objects: objects}
}

func (s *DownloadService) ReadDownload(ctx context.Context, user auth.User, id string) (binaryresource.Resource, error) {
	return s.readDownload(ctx, user, id, false)
}

func (s *DownloadService) activeDownloadAsset(ctx context.Context, user auth.User, id string) (FileAsset, error) {
	var asset FileAsset
	var err error
	if lifecycle, ok := s.store.(LifecycleStore); ok {
		scope, exists := auth.AccessScopeFromContext(ctx)
		if !exists {
			return FileAsset{}, ErrForbidden
		}
		asset, err = lifecycle.GetScoped(ctx, scope, id)
	} else {
		asset, err = s.store.Get(ctx, user.TenantID, id)
	}
	if err != nil {
		return FileAsset{}, err
	}
	if asset.Lifecycle != "" && asset.Lifecycle != LifecycleActive {
		return FileAsset{}, ErrNotActive
	}
	return asset, nil
}

func (s *DownloadService) readDownload(ctx context.Context, user auth.User, id string, workerDownload bool) (binaryresource.Resource, error) {
	asset, err := s.activeDownloadAsset(ctx, user, id)
	if err != nil {
		return binaryresource.Resource{}, err
	}
	resource := binaryresource.Resource{
		ContentType: asset.ContentType, Size: asset.SizeBytes,
		Disposition: mime.FormatMediaType("attachment", map[string]string{"filename": asset.OriginalName}),
		Open: func(ctx context.Context) (io.ReadCloser, error) {
			// 使用资产记录中的桶，不能用当前默认桶替换历史文件的实际位置。
			return s.objects.Get(ctx, asset.StorageBucket, asset.StorageKey)
		},
		OpenErrorMessage: "failed to read object storage",
		AuditAction:      "file.downloaded", AuditTargetType: "file_asset", AuditTargetID: asset.ID,
		AuditReason: "download private file",
	}
	if workerDownload {
		// 每次 Worker 下载都需校验当前租约；旧资产缺少有效摘要时也禁止缓存该响应。
		resource.BodyCacheControl = workerFileCacheControl
		if sum := fileSHA256(asset.HashSHA256); sum != nil {
			resource.ContentDigest = "sha-256=:" + base64.StdEncoding.EncodeToString(sum) + ":"
		}
	}
	return resource, nil
}

func fileSHA256(value string) []byte {
	sum, err := hex.DecodeString(value)
	if err != nil || len(sum) != sha256.Size {
		return nil
	}
	return sum
}

func WriteDownloadError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrNotActive) {
		httpx.Error(w, r, http.StatusConflict, "file_not_active", "file is not available for download")
		return
	}
	writeStoreError(w, r, err)
}

package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/binaryresourcehttp"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type Handler struct {
	store          Store
	objects        ObjectStorage
	audit          auth.Store
	cfg            config.FileConfig
	reconciliation ReconciliationReader
	downloads      *DownloadService
}

type workerProxyUploadResolver interface {
	ResolveWorkerProxyUpload(context.Context, workerruntime.Task, CreateAssetInput) (CreateAssetInput, error)
	ActivateWorkerProxyUpload(context.Context, workerruntime.Task, CreateAssetInput, FileAsset) (FileAsset, error)
}

func (h *Handler) WithReconciliationReader(reader ReconciliationReader) *Handler {
	h.reconciliation = reader
	return h
}

func (h *Handler) ReconciliationStatus(w http.ResponseWriter, r *http.Request) {
	if h.reconciliation == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "file_reconciliation_not_configured", "file reconciliation is not configured")
		return
	}
	run, findings, err := h.reconciliation.LatestReconciliation(r.Context())
	if err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, "file_reconciliation_load_failed", "failed to load file reconciliation status")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"run": run, "findings": findings})
}

func NewHandler(store Store, objects ObjectStorage, audit auth.Store, cfg config.FileConfig) *Handler {
	cfg = normalizeFileConfig(cfg)
	return &Handler{store: store, objects: objects, audit: audit, cfg: cfg, downloads: NewDownloadService(store, objects)}
}

func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxUploadBytes+1024*1024)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpx.Error(w, r, http.StatusRequestEntityTooLarge, "request_body_too_large", "request body is too large")
			return
		}
		httpx.Error(w, r, http.StatusBadRequest, "invalid_multipart", "multipart form is invalid or too large")
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "file_missing", "multipart field file is required")
		return
	}
	defer file.Close()

	info, ok := h.inspectUploadFile(w, r, file, header)
	if !ok {
		return
	}
	input, ok := h.uploadInput(w, r, user, header, info)
	if !ok {
		return
	}
	workerUpload := auth.IsServiceUser(user)
	if workerUpload {
		var err error
		input, err = h.authorizeWorkerProxyUpload(r.Context(), input)
		if err != nil {
			writeStoreError(w, r, err)
			return
		}
		// 持久对象键区分需经任务确认的待启用产物与可由通用巡检恢复的上传。
		input.StorageKey = workerProxyStoragePrefix(input.TenantID) + path.Base(input.StorageKey)
	}
	lifecycle, hasLifecycle := h.store.(LifecycleStore)
	existing, duplicate, ok := h.lookupUploadDuplicate(w, r, input, lifecycle, hasLifecycle, workerUpload)
	if !ok {
		return
	}
	if duplicate && (!hasLifecycle || existing.Lifecycle == LifecycleActive) {
		h.writeUploadDuplicate(w, r, input.OwnerType, existing)
		return
	}
	var asset FileAsset
	if hasLifecycle {
		asset, ok = h.pendingUploadAsset(w, r, input, lifecycle, existing, duplicate)
		if !ok {
			return
		}
		// 重试必须写入待处理资源记录的路径。BuildStorageKey 包含随机后缀，因此本次请求生成的键不同。
		input.StorageKey = asset.StorageKey
		input.StorageBucket = asset.StorageBucket
	}
	if !h.writeAndVerifyUpload(w, r, input, file, asset, lifecycle, duplicate) {
		return
	}
	h.finishUpload(w, r, input, asset, lifecycle, hasLifecycle)
}

type uploadFileInfo struct {
	originalName string
	contentType  string
	hashSHA256   string
}

// 文件在 Upload 内关闭；检查成功后流回到起点，后面的 Put 读取同一份上传内容。
func (h *Handler) inspectUploadFile(w http.ResponseWriter, r *http.Request, file multipart.File, header *multipart.FileHeader) (uploadFileInfo, bool) {
	if header.Size <= 0 || header.Size > h.cfg.MaxUploadBytes {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_file_size", fmt.Sprintf("file size must be between 1 and %d bytes", h.cfg.MaxUploadBytes))
		return uploadFileInfo{}, false
	}

	originalName, err := CleanFilename(header.Filename)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_filename", "file name is invalid")
		return uploadFileInfo{}, false
	}

	sample := make([]byte, 512)
	n, readErr := file.Read(sample)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		httpx.Error(w, r, http.StatusBadRequest, "file_read_failed", "failed to read uploaded file")
		return uploadFileInfo{}, false
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "file_seek_failed", "failed to inspect uploaded file")
		return uploadFileInfo{}, false
	}
	contentType, err := ValidateFileType(originalName, header.Header.Get("Content-Type"), SniffFileContentType(originalName, sample[:n]), h.cfg.AllowedExtensions)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "unsupported_file_type", "file type is not allowed")
		return uploadFileInfo{}, false
	}

	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "file_hash_failed", "failed to hash uploaded file")
		return uploadFileInfo{}, false
	}
	hashSHA256 := hex.EncodeToString(hash.Sum(nil))
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "file_seek_failed", "failed to prepare uploaded file")
		return uploadFileInfo{}, false
	}
	return uploadFileInfo{originalName: originalName, contentType: contentType, hashSHA256: hashSHA256}, true
}

func (h *Handler) uploadInput(w http.ResponseWriter, r *http.Request, user auth.User, header *multipart.FileHeader, info uploadFileInfo) (CreateAssetInput, bool) {
	ownerType := strings.TrimSpace(r.FormValue("owner_type"))
	if ownerType == "" {
		ownerType = "generic"
	}
	if !ValidateOwnerType(ownerType) {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_owner_type", "owner_type is not supported")
		return CreateAssetInput{}, false
	}
	ownerID := strings.TrimSpace(r.FormValue("owner_id"))
	if ownerID != "" && !IsUUIDLike(ownerID) {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_owner_id", "owner_id must be a UUID")
		return CreateAssetInput{}, false
	}
	schoolID := strings.TrimSpace(r.FormValue("school_id"))
	examID := strings.TrimSpace(r.FormValue("exam_id"))
	submissionID := strings.TrimSpace(r.FormValue("submission_id"))
	for field, value := range map[string]string{"school_id": schoolID, "exam_id": examID, "submission_id": submissionID} {
		if value != "" && !IsUUIDLike(value) {
			httpx.Error(w, r, http.StatusBadRequest, "invalid_"+field, field+" must be a UUID")
			return CreateAssetInput{}, false
		}
	}
	if !ValidateOwnerReferences(ownerType, ownerID, examID, submissionID) {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_owner_reference", "file owner metadata is inconsistent")
		return CreateAssetInput{}, false
	}
	storageKey, err := BuildStorageKey(user.TenantID, info.hashSHA256, info.originalName)
	if err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, "storage_key_failed", "failed to create storage key")
		return CreateAssetInput{}, false
	}
	return CreateAssetInput{
		TenantID: user.TenantID, SchoolID: schoolID, ExamID: examID, SubmissionID: submissionID,
		OwnerType: ownerType, OwnerID: ownerID, OriginalName: info.originalName, ContentType: info.contentType,
		SizeBytes: header.Size, HashSHA256: info.hashSHA256, StorageBucket: h.cfg.Bucket, StorageKey: storageKey,
		Visibility: "private", UploadedBy: user.ID,
	}, true
}

// Worker 的学校、考试、答卷和上传者由持久任务来源取得，权限止于该任务的产物。
func (h *Handler) authorizeWorkerProxyUpload(ctx context.Context, input CreateAssetInput) (CreateAssetInput, error) {
	task, authorized := workerruntime.TaskCapabilityFromContext(ctx)
	resolver, canResolve := h.store.(workerProxyUploadResolver)
	if !authorized || !canResolve {
		return CreateAssetInput{}, ErrForbidden
	}
	return resolver.ResolveWorkerProxyUpload(ctx, task, input)
}

func (h *Handler) lookupUploadDuplicate(w http.ResponseWriter, r *http.Request, input CreateAssetInput, lifecycle LifecycleStore, hasLifecycle, workerUpload bool) (FileAsset, bool, bool) {
	var accessScope auth.AccessScope
	if hasLifecycle {
		scope, ok := auth.AccessScopeFromContext(r.Context())
		if !ok {
			httpx.Error(w, r, http.StatusForbidden, "access_scope_missing", "no valid data access scope is assigned")
			return FileAsset{}, false, false
		}
		if !workerUpload {
			if err := lifecycle.ValidateCreateScope(r.Context(), scope, input); err != nil {
				writeStoreError(w, r, err)
				return FileAsset{}, false, false
			}
		}
		accessScope = scope
	}

	existing, duplicate, err := h.store.FindDuplicate(r.Context(), input.TenantID, input.OwnerType, input.OwnerID, input.HashSHA256)
	if err != nil {
		writeStoreError(w, r, err)
		return FileAsset{}, false, false
	}
	if duplicate && hasLifecycle {
		// 重复项查询覆盖整个租户。返回已持久化资源或写入其存储键前，须对该资源本身授权；请求元数据不能证明已有对象属于调用方的数据作用域。
		if workerUpload {
			// 仅检查该重复项，仍走 GetScoped 的题库 ACL。旧代理记录可能没有学校或答卷字段。
			accessScope.FileIDs = []string{existing.ID}
		}
		existing, err = lifecycle.GetScoped(r.Context(), accessScope, existing.ID)
		if err == nil && workerUpload && !matchesWorkerUploadAsset(existing, input) {
			err = ErrForbidden
		}
		if err == nil && (existing.Lifecycle == LifecyclePendingUpload || existing.Lifecycle == LifecycleUploadFailed) &&
			workerUpload != strings.HasPrefix(existing.StorageKey, workerProxyStoragePrefix(existing.TenantID)) {
			// 普通上传不能恢复旧代理的待确认文件，旧代理也不能接手其他入口预留的文件。
			err = ErrForbidden
		}
		if err != nil {
			writeStoreError(w, r, err)
			return FileAsset{}, false, false
		}
	}
	return existing, duplicate, true
}

func matchesWorkerUploadAsset(asset FileAsset, input CreateAssetInput) bool {
	// 旧版质检回执必须带有明确答卷。其它旧代理记录可能早于这些作用域字段。
	submissionMatches := asset.SubmissionID == input.SubmissionID || (asset.SubmissionID == "" && input.OwnerType != normalizedWorkerOwner)
	return asset.TenantID == input.TenantID && asset.OwnerType == input.OwnerType && asset.OwnerID == input.OwnerID &&
		asset.ExamID == input.ExamID && asset.HashSHA256 == input.HashSHA256 && asset.SizeBytes == input.SizeBytes &&
		asset.ContentType == input.ContentType && asset.Visibility == input.Visibility &&
		(asset.SchoolID == "" || asset.SchoolID == input.SchoolID) && submissionMatches
}

func (h *Handler) writeUploadDuplicate(w http.ResponseWriter, r *http.Request, ownerType string, existing FileAsset) {
	// 考试材料导入是可重试工作流。重新上传相同材料应复用启用的资源，使失败导入能关联新来源并再次执行，不重复占用对象存储。
	if ownerType == "import" {
		httpx.JSON(w, http.StatusOK, map[string]any{
			"file":      existing.Response(),
			"duplicate": true,
		})
		return
	}
	httpx.JSON(w, http.StatusConflict, map[string]any{
		"request_id": logger.RequestID(r.Context()),
		"error": map[string]string{
			"code":    "duplicate_file",
			"message": "same file already exists for this owner",
		},
		"existing_file": existing.Response(),
	})
}

func (h *Handler) pendingUploadAsset(w http.ResponseWriter, r *http.Request, input CreateAssetInput, lifecycle LifecycleStore, existing FileAsset, duplicate bool) (FileAsset, bool) {
	if duplicate && existing.Lifecycle == LifecycleMissingObject {
		if _, ok := h.store.(MissingObjectRecovery); !ok {
			httpx.Error(w, r, http.StatusServiceUnavailable, "missing_object_recovery_unavailable", "missing object recovery is unavailable")
			return FileAsset{}, false
		}
	}
	if duplicate && (existing.Lifecycle == LifecyclePendingUpload || existing.Lifecycle == LifecycleUploadFailed || existing.Lifecycle == LifecycleMissingObject) {
		return existing, true
	}
	asset, err := lifecycle.CreatePending(r.Context(), input)
	if err != nil {
		writeStoreError(w, r, err)
		return FileAsset{}, false
	}
	return asset, true
}

func (h *Handler) writeAndVerifyUpload(w http.ResponseWriter, r *http.Request, input CreateAssetInput, file multipart.File, asset FileAsset, lifecycle LifecycleStore, duplicate bool) bool {
	var err error
	if storage, ok := h.objects.(*MinIOObjectStorage); ok && lifecycle != nil && storage.trustedResponse && input.SizeBytes <= maxSinglePutBytes {
		// 恢复沿用资产记录的内容类型，避免用不同文件名的重试修改原对象元数据。
		input.ContentType = asset.ContentType
		err = storage.putVerifiedUpload(r.Context(), input, file, duplicate)
	} else if err = h.objects.Put(r.Context(), input.StorageBucket, input.StorageKey, file, input.SizeBytes, input.ContentType); err == nil {
		if err = h.verifyStoredObject(r, input.StorageBucket, input.StorageKey, input.SizeBytes, input.HashSHA256); err != nil {
			err = fmt.Errorf("%w: %w", errUploadVerification, err)
		}
	}
	if err == nil {
		return true
	}
	detail, code, message := "object_put_failed", "object_storage_failed", "failed to write object storage"
	if errors.Is(err, errUploadVerification) {
		detail, code, message = "object_verification_failed", "object_verification_failed", "uploaded object could not be verified"
	}
	// Worker 失败时保留待确认资产，新尝试按相同摘要续用该对象并重新核对租约。
	if lifecycle != nil && asset.Lifecycle == LifecyclePendingUpload && !auth.IsServiceUser(mustUser(r)) {
		_, _ = lifecycle.MarkUploadFailed(r.Context(), input.TenantID, asset.ID, asset.Revision, detail)
	}
	httpx.Error(w, r, http.StatusBadGateway, code, message)
	return false
}

func (h *Handler) finishUpload(w http.ResponseWriter, r *http.Request, input CreateAssetInput, asset FileAsset, lifecycle LifecycleStore, hasLifecycle bool) {
	var err error
	if hasLifecycle {
		if task, worker := workerruntime.TaskCapabilityFromContext(r.Context()); worker {
			// 存储写入期间可能发生接管。只有当前租约能发布代理产物。
			asset, err = h.store.(workerProxyUploadResolver).ActivateWorkerProxyUpload(r.Context(), task, input, asset)
		} else if asset.Lifecycle == LifecycleMissingObject {
			asset, err = h.store.(MissingObjectRecovery).RecoverMissing(r.Context(), input.TenantID, asset.ID, asset.Revision)
		} else {
			asset, err = lifecycle.Activate(r.Context(), input.TenantID, asset.ID, asset.Revision)
		}
		if err != nil {
			// 保留对象和待处理元数据，使重试可安全核对固定存储键，避免创建孤立对象。
			writeStoreError(w, r, err)
			return
		}
	} else {
		asset, err = h.store.Create(r.Context(), input)
		if err != nil {
			_ = h.objects.Remove(r.Context(), h.cfg.Bucket, input.StorageKey)
			writeStoreError(w, r, err)
			return
		}
	}
	h.auditAction(r, "file.uploaded", "file_asset", asset.ID, "upload private file")
	httpx.JSON(w, http.StatusCreated, map[string]any{"file": asset.Response()})
}

func (h *Handler) verifyStoredObject(r *http.Request, bucket, key string, expectedSize int64, expectedHash string) error {
	stored, err := h.objects.Get(r.Context(), bucket, key)
	if err != nil {
		return err
	}
	defer stored.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, stored)
	if err != nil || size != expectedSize || hex.EncodeToString(hash.Sum(nil)) != expectedHash {
		return ErrStorageFailure
	}
	return nil
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	asset, err := h.getScoped(r, user, r.PathValue("id"))
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"file": asset.Response()})
}

func (h *Handler) Download(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	_, hasTaskCapability := workerruntime.TaskCapabilityFromContext(r.Context())
	workerDownload := r.Method == http.MethodGet && auth.IsServiceUser(user) && hasTaskCapability
	resource, err := h.downloads.readDownload(r.Context(), user, r.PathValue("id"), workerDownload)
	if err != nil {
		WriteDownloadError(w, r, err)
		return
	}
	binaryresourcehttp.Serve(w, r, resource, h.audit)
}

func normalizeFileConfig(cfg config.FileConfig) config.FileConfig {
	if cfg.Bucket == "" {
		cfg.Bucket = "edugrade-files"
	}
	if cfg.MaxUploadBytes <= 0 {
		cfg.MaxUploadBytes = 100 * 1024 * 1024
	}
	if len(cfg.AllowedExtensions) == 0 {
		cfg.AllowedExtensions = []string{".pdf", ".png", ".jpg", ".jpeg", ".tif", ".tiff", ".csv", ".docx"}
	}
	return cfg
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	lifecycle, hasLifecycle := h.store.(LifecycleStore)
	if !hasLifecycle {
		asset, err := h.store.Delete(r.Context(), user.TenantID, r.PathValue("id"))
		if err != nil {
			writeStoreError(w, r, err)
			return
		}
		cleanup := "removed"
		if err := h.objects.Remove(r.Context(), asset.StorageBucket, asset.StorageKey); err != nil {
			cleanup = "pending"
		}
		h.auditAction(r, "file.deleted", "file_asset", asset.ID, "delete private file")
		httpx.JSON(w, http.StatusOK, map[string]any{"status": "deleted", "object_cleanup": cleanup})
		return
	}
	scope, ok := auth.AccessScopeFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusForbidden, "access_scope_missing", "no valid data access scope is assigned")
		return
	}
	current, err := lifecycle.GetScoped(r.Context(), scope, r.PathValue("id"))
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	// 数据库与对象存储不共用事务；先记录待删状态，清理失败后保留可重试的进度。
	asset, err := lifecycle.BeginDelete(r.Context(), scope, current.ID, current.Revision)
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	if err := h.objects.Remove(r.Context(), asset.StorageBucket, asset.StorageKey); err != nil {
		_, _ = lifecycle.MarkDeleteFailed(r.Context(), user.TenantID, asset.ID, asset.Revision, "object_remove_failed")
		h.auditAction(r, "file.delete_pending", "file_asset", asset.ID, "object cleanup requires retry")
		httpx.Error(w, r, http.StatusServiceUnavailable, "object_cleanup_pending", "file deletion is pending storage cleanup; retry later")
		return
	}
	asset, err = lifecycle.CompleteDelete(r.Context(), user.TenantID, asset.ID, asset.Revision)
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	h.auditAction(r, "file.deleted", "file_asset", asset.ID, "delete private file")
	httpx.JSON(w, http.StatusOK, map[string]any{"status": "deleted", "object_cleanup": "removed"})
}

func (h *Handler) getScoped(r *http.Request, user auth.User, id string) (FileAsset, error) {
	if lifecycle, ok := h.store.(LifecycleStore); ok {
		scope, exists := auth.AccessScopeFromContext(r.Context())
		if !exists {
			return FileAsset{}, ErrForbidden
		}
		return lifecycle.GetScoped(r.Context(), scope, id)
	}
	return h.store.Get(r.Context(), user.TenantID, id)
}

func writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.Error(w, r, http.StatusNotFound, "file_not_found", "file asset not found")
	case errors.Is(err, ErrDuplicateFile):
		httpx.Error(w, r, http.StatusConflict, "duplicate_file", "same file already exists for this owner")
	case errors.Is(err, ErrForbidden):
		httpx.Error(w, r, http.StatusForbidden, "file_access_forbidden", "file is outside the current data access scope")
	case errors.Is(err, ErrConflict):
		httpx.Error(w, r, http.StatusConflict, "resource_version_conflict", "file state changed; refresh and retry")
	default:
		httpx.Error(w, r, http.StatusInternalServerError, "file_operation_failed", "file operation failed")
	}
}

func mustUser(r *http.Request) auth.User {
	user, _ := auth.UserFromContext(r.Context())
	return user
}

func (h *Handler) auditAction(r *http.Request, action string, targetType string, targetID string, reason string) {
	user := mustUser(r)
	auth.RecordAudit(r.Context(), h.audit, auth.AuditEvent{
		TenantID:   user.TenantID,
		ActorID:    user.ID,
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		Reason:     reason,
		IPAddress:  httpx.ClientIP(r),
		UserAgent:  r.UserAgent(),
		RequestID:  logger.RequestID(r.Context()),
	})
}

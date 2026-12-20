package imagequality

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type normalizedWorkerUploads struct {
	store   files.WorkerUploadStore
	storage files.WorkerUploadStorage
	config  config.FileConfig
}

// WithWorkerUpload 仅在有持久意图记录及可信对象存储时提供直传，其余部署继续使用旧槽。
func (h *Handler) WithWorkerUpload(objects files.ObjectStorage, cfg config.FileConfig) *Handler {
	store, hasStore := h.files.(files.WorkerUploadStore)
	storage, hasSigner := objects.(files.WorkerUploadStorage)
	if hasStore && hasSigner && !nilDependency(store) && !nilDependency(storage) &&
		storage.SupportsWorkerDirectUpload() && cfg.Bucket != "" && cfg.MaxUploadBytes > 0 {
		h.uploads = &normalizedWorkerUploads{store: store, storage: storage, config: cfg}
	}
	return h
}

// PrepareNormalizedUpload 根据任务来源分配上传意图。客户端只提供文件属性，不能选择答卷或学校。
func (h *Handler) PrepareNormalizedUpload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var input struct {
		LeaseToken  string `json:"lease_token"`
		ContentType string `json:"content_type"`
		ByteSize    int64  `json:"byte_size"`
		SHA256      string `json:"sha256"`
		PixelWidth  int    `json:"pixel_width"`
		PixelHeight int    `json:"pixel_height"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	lease, deadline, ok := normalizedUploadLease(r, input.LeaseToken)
	if !ok {
		writeStoreError(w, r, ErrLeaseMismatch)
		return
	}
	if h.uploads == nil {
		httpx.Error(w, r, http.StatusNotImplemented, "worker_upload_unavailable", "worker direct upload is unavailable")
		return
	}
	rawHash, err := hex.DecodeString(input.SHA256)
	if err != nil || len(rawHash) != sha256.Size || input.SHA256 != strings.ToLower(input.SHA256) ||
		input.ContentType != "image/png" || input.ByteSize <= 0 || input.ByteSize > h.uploads.config.MaxUploadBytes ||
		input.PixelWidth <= 0 || input.PixelHeight <= 0 {
		writeNormalizedUploadError(w, r, files.ErrInvalidFile)
		return
	}
	intent, err := h.uploads.store.PrepareWorkerUpload(r.Context(), lease, files.WorkerUploadInput{
		Bucket: h.uploads.config.Bucket, ContentType: input.ContentType, SHA256: input.SHA256, SizeBytes: input.ByteSize,
	})
	if err != nil {
		writeNormalizedUploadError(w, r, err)
		return
	}
	if intent.Asset != nil {
		httpx.JSON(w, http.StatusCreated, map[string]any{"existing_file": normalizedUploadFile(*intent.Asset)})
		return
	}
	if intent.ExpiresAt.Before(deadline) {
		deadline = intent.ExpiresAt
	}
	ticket, err := h.uploads.storage.PresignWorkerUpload(r.Context(), normalizedIntentAsset(intent), deadline)
	if err != nil {
		writeNormalizedUploadError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{
		"file_id": intent.ID, "upload_url": ticket.URL, "upload_method": http.MethodPut, "upload_headers": ticket.Headers,
		"expires_at": ticket.ExpiresAt, "expected_sha256": intent.SHA256,
	})
}

// CommitNormalizedUpload 在无锁 HEAD 前后核对当前任务。数据库锁内再次验证并执行唯一提交。
func (h *Handler) CommitNormalizedUpload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if h.uploads == nil {
		httpx.Error(w, r, http.StatusNotImplemented, "worker_upload_unavailable", "worker direct upload is unavailable")
		return
	}
	var input struct {
		LeaseToken string `json:"lease_token"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	lease, _, ok := normalizedUploadLease(r, input.LeaseToken)
	if !ok {
		writeStoreError(w, r, ErrLeaseMismatch)
		return
	}
	intent, err := h.uploads.store.GetWorkerUpload(r.Context(), lease, r.PathValue("fileId"))
	if err != nil {
		writeNormalizedUploadError(w, r, err)
		return
	}
	if intent.Asset != nil {
		httpx.JSON(w, http.StatusOK, map[string]any{"file": normalizedUploadFile(*intent.Asset)})
		return
	}
	verified, err := h.uploads.storage.VerifyWorkerUpload(r.Context(), normalizedIntentAsset(intent))
	if err != nil {
		writeNormalizedUploadError(w, r, err)
		return
	}
	if !verified {
		httpx.Error(w, r, http.StatusConflict, "worker_upload_object_unverified", "uploaded object has not been verified")
		return
	}
	asset, err := h.uploads.store.CommitWorkerUpload(r.Context(), lease, intent.ID)
	if err != nil {
		writeNormalizedUploadError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"file": normalizedUploadFile(asset)})
}

func normalizedUploadLease(r *http.Request, token string) (files.WorkerUploadLease, time.Time, bool) {
	task, ok := workerruntime.TaskCapabilityFromContext(r.Context())
	user := mustUser(r)
	if !ok || token == "" || task.LeaseToken != token || task.TenantID != user.TenantID ||
		task.SourceType != "image_quality_run" || task.SourceID == "" || task.WorkerService != "image-quality-worker" ||
		task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.After(time.Now()) {
		return files.WorkerUploadLease{}, time.Time{}, false
	}
	return files.WorkerUploadLease{
		TenantID: user.TenantID, ActorID: user.ID, RunID: task.SourceID, TaskID: task.ID,
		Token: token, WorkerInstanceID: task.WorkerInstanceID, AttemptNo: task.AttemptCount,
	}, *task.LeaseExpiresAt, true
}

func normalizedIntentAsset(intent files.WorkerUploadIntent) files.FileAsset {
	return files.FileAsset{
		ID: intent.ID, StorageBucket: intent.Bucket, StorageKey: intent.Key,
		ContentType: intent.ContentType, HashSHA256: intent.SHA256, SizeBytes: intent.SizeBytes,
	}
}

func normalizedUploadFile(asset files.FileAsset) map[string]string {
	return map[string]string{"id": asset.ID, "hash_sha256": asset.HashSHA256}
}

func writeNormalizedUploadError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, files.ErrInvalidFile):
		writeStoreError(w, r, ErrInvalidInput)
	case errors.Is(err, files.ErrConflict):
		httpx.Error(w, r, http.StatusConflict, "worker_upload_conflict", "worker upload conflicts with the current task")
	case errors.Is(err, files.ErrUploadReceiptObjectBusy):
		// 对象冲突不使校验通过的上传失效。返回临时错误，保留当前 Worker 租约。
		httpx.Error(w, r, http.StatusServiceUnavailable, "worker_upload_object_unavailable", "worker upload object is temporarily unavailable")
	case errors.Is(err, files.ErrStorageFailure):
		httpx.Error(w, r, http.StatusBadGateway, "worker_upload_storage_failed", "worker upload storage is unavailable")
	default:
		writeStoreError(w, r, err)
	}
}

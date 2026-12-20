package capture

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

type decodeWorkerUploads struct {
	store   DecodeUploadStore
	storage files.WorkerUploadStorage
	config  config.FileConfig
}

var _ DecodeUploadStore = (*PostgresStore)(nil)

// WithDecodeWorkerUpload 只在对象存储能校验完整摘要且数据库能持久记录意图时启用。
func (h *Handler) WithDecodeWorkerUpload(storage files.WorkerUploadStorage, cfg config.FileConfig) *Handler {
	store, ok := h.store.(DecodeUploadStore)
	if ok && storage != nil && storage.SupportsWorkerDirectUpload() && cfg.Bucket != "" && cfg.MaxUploadBytes > 0 {
		h.decodeUploads = &decodeWorkerUploads{store: store, storage: storage, config: cfg}
	}
	return h
}

type prepareDecodeUploadRequest struct {
	LeaseToken  string `json:"lease_token"`
	SourceIndex int    `json:"source_index"`
	ContentType string `json:"content_type"`
	ByteSize    int64  `json:"byte_size"`
	SHA256      string `json:"sha256"`
	Width       int    `json:"pixel_width"`
	Height      int    `json:"pixel_height"`
}

type workerOutputUploadReceipt struct {
	IntentID       string            `json:"intent_id"`
	ExpectedSHA256 string            `json:"expected_sha256"`
	Verified       bool              `json:"verified"`
	UploadURL      string            `json:"upload_url,omitempty"`
	UploadMethod   string            `json:"upload_method,omitempty"`
	UploadHeaders  map[string]string `json:"upload_headers,omitempty"`
	ExpiresAt      *time.Time        `json:"expires_at,omitempty"`
}

// PrepareDecodeUpload 仅为当前解码尝试的指定页签发不可覆盖的地址。对象实际归属由持久任务和数据库确定。
func (h *Handler) PrepareDecodeUpload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var input prepareDecodeUploadRequest
	if !decodeStrict(w, r, &input) {
		return
	}
	lease, deadline, ok := requireDecodeUploadLease(w, r, input.LeaseToken)
	if !ok || !h.requireDecodeUploadSupport(w, r) {
		return
	}
	if !validWorkerPNGMetadata(input.ContentType, input.SHA256, input.ByteSize, h.decodeUploads.config.MaxUploadBytes) ||
		input.SourceIndex <= 0 || input.SourceIndex > decodeUploadMaxPages ||
		input.Width <= 0 || input.Width > math.MaxInt32 || input.Height <= 0 || input.Height > math.MaxInt32 {
		writeError(w, r, ErrInvalidInput)
		return
	}
	intent, err := h.decodeUploads.store.PrepareDecodeUpload(r.Context(), lease, DecodeUploadInput{
		Bucket: h.decodeUploads.config.Bucket, SHA256: input.SHA256, SizeBytes: input.ByteSize,
		SourceIndex: input.SourceIndex, Width: input.Width, Height: input.Height,
	})
	if err != nil {
		writeWorkerOutputUploadError(w, r, err)
		return
	}
	writePreparedWorkerOutput(w, r, h.decodeUploads.storage, intent, deadline)
}

// CommitDecodeUpload 校验单个对象的存储摘要。验证意图仍不等于产生文件资产，资产随任务结果原子提交。
func (h *Handler) CommitDecodeUpload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var input struct {
		LeaseToken string `json:"lease_token"`
	}
	if !decodeStrict(w, r, &input) {
		return
	}
	lease, _, ok := requireDecodeUploadLease(w, r, input.LeaseToken)
	if !ok || !h.requireDecodeUploadSupport(w, r) {
		return
	}
	intentID, err := uuid.Parse(r.PathValue("intentId"))
	if err != nil {
		writeError(w, r, ErrInvalidInput)
		return
	}
	intent, err := h.decodeUploads.store.ReadDecodeUpload(r.Context(), lease, intentID.String())
	if err != nil {
		writeWorkerOutputUploadError(w, r, err)
		return
	}
	writeVerifiedWorkerOutput(w, r, h.decodeUploads.storage, intent, func(ctx context.Context) (DecodeUploadIntent, error) {
		return h.decodeUploads.store.VerifyDecodeUpload(ctx, lease, intentID.String())
	})
}

func (h *Handler) requireDecodeUploadSupport(w http.ResponseWriter, r *http.Request) bool {
	if h.decodeUploads == nil {
		httpx.Error(w, r, http.StatusNotImplemented, "capture_decode_upload_unavailable", "capture decode direct upload is unavailable")
		return false
	}
	return true
}

func requireDecodeUploadLease(w http.ResponseWriter, r *http.Request, token string) (DecodeUploadLease, time.Time, bool) {
	task, ok := requireWorkerOutputLease(w, r, token, "fileId", "capture_file", "capture_file_decode")
	if !ok {
		return DecodeUploadLease{}, time.Time{}, false
	}
	return DecodeUploadLease{
		TenantID: task.TenantID, FileID: task.SourceID, TaskID: task.ID, Token: token,
		InstanceID: task.WorkerInstanceID, AttemptNo: task.AttemptCount,
	}, *task.LeaseExpiresAt, true
}

func requireWorkerOutputLease(w http.ResponseWriter, r *http.Request, token, pathParam, sourceType, taskType string) (workerruntime.Task, bool) {
	task, ok := workerruntime.TaskCapabilityFromContext(r.Context())
	user := mustUser(r)
	sourceID := r.PathValue(pathParam)
	// 仅信任通过 TaskScope 加载的持久任务。目标租户由该任务决定，而不是由请求头或正文指定。
	if !ok || auth.WorkerRole(user) != auth.RolePageProcessingWorker || user.TenantID == "" || task.TenantID != user.TenantID ||
		sourceID == "" || task.SourceID != sourceID || task.SourceType != sourceType || task.TaskType != taskType ||
		task.QueueName != "page-processing" || task.WorkerService != "page-processing" ||
		task.ID == "" || token == "" || task.LeaseToken != token || task.AttemptCount < 1 ||
		task.WorkerInstanceID == "" || task.WorkerInstanceID != strings.TrimSpace(r.Header.Get(workerruntime.WorkerInstanceIDHeader)) ||
		(task.Status != workerruntime.StatusLeased && task.Status != workerruntime.StatusRunning) ||
		task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.After(time.Now()) {
		httpx.Error(w, r, http.StatusForbidden, "worker_scope_forbidden", "current page-processing task lease is required")
		return workerruntime.Task{}, false
	}
	return task, true
}

func validWorkerPNGMetadata(contentType, sha string, size, limit int64) bool {
	return contentType == "image/png" && size > 0 && size <= limit && validDecodeUploadDigest(sha)
}

func writePreparedWorkerOutput(w http.ResponseWriter, r *http.Request, storage files.WorkerUploadStorage, intent DecodeUploadIntent, deadline time.Time) {
	receipt := workerOutputReceipt(intent)
	if !intent.Verified {
		// 对象签名在意图事务提交后进行，且不能延长当前租约或意图的既有回收窗口。
		if intent.ExpiresAt.Before(deadline) {
			deadline = intent.ExpiresAt
		}
		ticket, err := storage.PresignWorkerUpload(r.Context(), intent.Asset, deadline)
		if err != nil {
			writeWorkerOutputUploadError(w, r, files.ErrStorageFailure)
			return
		}
		receipt.UploadURL, receipt.UploadMethod = ticket.URL, http.MethodPut
		receipt.UploadHeaders, receipt.ExpiresAt = ticket.Headers, &ticket.ExpiresAt
	}
	httpx.JSON(w, http.StatusCreated, receipt)
}

func writeVerifiedWorkerOutput(w http.ResponseWriter, r *http.Request, storage files.WorkerUploadStorage, intent DecodeUploadIntent, verify func(context.Context) (DecodeUploadIntent, error)) {
	if !intent.Verified {
		// HEAD 不占用数据库锁。写回前由存储事务按同一尝试重新验证租约。
		verified, err := storage.VerifyWorkerUpload(r.Context(), intent.Asset)
		if err != nil {
			writeWorkerOutputUploadError(w, r, files.ErrStorageFailure)
			return
		}
		if !verified {
			httpx.Error(w, r, http.StatusConflict, "worker_upload_object_unverified", "uploaded object has not been verified")
			return
		}
		intent, err = verify(r.Context())
		if err != nil {
			writeWorkerOutputUploadError(w, r, err)
			return
		}
	}
	httpx.JSON(w, http.StatusOK, workerOutputReceipt(intent))
}

func workerOutputReceipt(intent DecodeUploadIntent) workerOutputUploadReceipt {
	return workerOutputUploadReceipt{IntentID: intent.Asset.ID, ExpectedSHA256: intent.Asset.HashSHA256, Verified: intent.Verified}
}

func writeWorkerOutputUploadError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, files.ErrInvalidFile):
		writeError(w, r, ErrInvalidInput)
	case errors.Is(err, files.ErrStorageFailure):
		httpx.Error(w, r, http.StatusBadGateway, "worker_upload_storage_failed", "worker upload storage is unavailable")
	default:
		writeCaptureCompletionError(w, r, err)
	}
}

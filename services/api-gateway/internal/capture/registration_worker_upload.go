package capture

import (
	"context"
	"net/http"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

type registrationWorkerUploads struct {
	store   RegistrationUploadStore
	storage files.WorkerUploadStorage
	config  config.FileConfig
}

var _ RegistrationUploadStore = (*PostgresStore)(nil)

// WithRegistrationWorkerUpload 仅在数据库和对象校验能力都具备时开放配准直传。
func (h *Handler) WithRegistrationWorkerUpload(storage files.WorkerUploadStorage, cfg config.FileConfig) *Handler {
	store, ok := h.store.(RegistrationUploadStore)
	if ok && storage != nil && storage.SupportsWorkerDirectUpload() && cfg.Bucket != "" && cfg.MaxUploadBytes > 0 {
		h.registrationUploads = &registrationWorkerUploads{store: store, storage: storage, config: cfg}
	}
	return h
}

// PrepareRegistrationUpload 为任务的整页、逐题或评分组槽位签发地址，实际成员归属由数据库验证。
func (h *Handler) PrepareRegistrationUpload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var input struct {
		LeaseToken  string `json:"lease_token"`
		SlotKind    string `json:"slot_kind"`
		SlotKey     string `json:"slot_key"`
		ContentType string `json:"content_type"`
		ByteSize    int64  `json:"byte_size"`
		SHA256      string `json:"sha256"`
	}
	if !decodeStrict(w, r, &input) {
		return
	}
	lease, deadline, ok := requireRegistrationUploadLease(w, r, input.LeaseToken)
	if !ok || !h.requireRegistrationUploadSupport(w, r) {
		return
	}
	uploads := h.registrationUploads
	if !validRegistrationUploadSlotShape(input.SlotKind, input.SlotKey) ||
		!validWorkerPNGMetadata(input.ContentType, input.SHA256, input.ByteSize, uploads.config.MaxUploadBytes) {
		writeError(w, r, ErrInvalidInput)
		return
	}
	intent, err := uploads.store.PrepareRegistrationUpload(r.Context(), lease, RegistrationUploadInput{
		Bucket: uploads.config.Bucket, SHA256: input.SHA256, SizeBytes: input.ByteSize,
		SlotKind: input.SlotKind, SlotKey: input.SlotKey,
	})
	if err != nil {
		writeWorkerOutputUploadError(w, r, err)
		return
	}
	writePreparedWorkerOutput(w, r, uploads.storage, intent, deadline)
}

// CommitRegistrationUpload 只确认对象摘要。提交配准结果时才按冻结槽位关联正式资产。
func (h *Handler) CommitRegistrationUpload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var input struct {
		LeaseToken string `json:"lease_token"`
	}
	if !decodeStrict(w, r, &input) {
		return
	}
	lease, _, ok := requireRegistrationUploadLease(w, r, input.LeaseToken)
	if !ok || !h.requireRegistrationUploadSupport(w, r) {
		return
	}
	intentID := r.PathValue("intentId")
	if !db.IsCanonicalUUID(intentID) {
		writeError(w, r, ErrInvalidInput)
		return
	}
	uploads := h.registrationUploads
	intent, err := uploads.store.ReadRegistrationUpload(r.Context(), lease, intentID)
	if err != nil {
		writeWorkerOutputUploadError(w, r, err)
		return
	}
	writeVerifiedWorkerOutput(w, r, uploads.storage, intent, func(ctx context.Context) (DecodeUploadIntent, error) {
		return uploads.store.VerifyRegistrationUpload(ctx, lease, intentID)
	})
}

func (h *Handler) requireRegistrationUploadSupport(w http.ResponseWriter, r *http.Request) bool {
	if h.registrationUploads == nil {
		httpx.Error(w, r, http.StatusNotImplemented, "registration_upload_unavailable", "registration direct upload is unavailable")
		return false
	}
	return true
}

func requireRegistrationUploadLease(w http.ResponseWriter, r *http.Request, token string) (RegistrationUploadLease, time.Time, bool) {
	task, ok := requireWorkerOutputLease(w, r, token, "runId", "page_registration_run", "page_registration")
	if !ok {
		return RegistrationUploadLease{}, time.Time{}, false
	}
	return RegistrationUploadLease{
		TenantID: task.TenantID, RunID: task.SourceID, TaskID: task.ID, Token: token,
		InstanceID: task.WorkerInstanceID, AttemptNo: task.AttemptCount,
	}, *task.LeaseExpiresAt, true
}

func validRegistrationUploadSlotShape(kind, key string) bool {
	switch kind {
	case "registered_page":
		return key == "page"
	case "question_crop":
		return db.IsCanonicalUUID(key)
	case "grading_group_crop":
		// 槽位键是冻结组的原始标识。长度以 UTF-8 字节计。
		return key != "" && len(key) <= 128 && key == strings.TrimSpace(key)
	default:
		return false
	}
}

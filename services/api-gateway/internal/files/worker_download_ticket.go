package files

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const (
	workerDownloadTicketTTL = 120 * time.Second
	workerFileCacheControl  = "private, no-store, no-transform"
)

var errDownloadTicketUnavailable = errors.New("file download ticket unavailable")

type workerDownloadTicket struct {
	URL       string    `json:"url"`
	SHA256    string    `json:"sha256"`
	SizeBytes int64     `json:"size_bytes"`
	ExpiresAt time.Time `json:"expires_at"`
}

type downloadURLSigner interface {
	PresignDownload(context.Context, string, string, time.Time) (string, time.Time, error)
}

func (s *DownloadService) issueWorkerDownloadTicket(ctx context.Context, user auth.User, id string, leaseExpiresAt time.Time) (workerDownloadTicket, error) {
	// 签发票据前必须走与网关下载相同的租户、作用域和文件状态查询。
	if _, ok := s.store.(LifecycleStore); !ok {
		return workerDownloadTicket{}, errDownloadTicketUnavailable
	}
	asset, err := s.activeDownloadAsset(ctx, user, id)
	if err != nil {
		return workerDownloadTicket{}, err
	}
	digest := fileSHA256(asset.HashSHA256)
	signer, supported := s.objects.(downloadURLSigner)
	if !supported || asset.Lifecycle != LifecycleActive || digest == nil || asset.SizeBytes <= 0 {
		return workerDownloadTicket{}, errDownloadTicketUnavailable
	}
	deadline := time.Now().Add(workerDownloadTicketTTL)
	if leaseExpiresAt.Before(deadline) {
		deadline = leaseExpiresAt
	}
	url, expires, err := signer.PresignDownload(ctx, asset.StorageBucket, asset.StorageKey, deadline)
	if err != nil {
		return workerDownloadTicket{}, err
	}
	if !expires.After(time.Now()) || expires.After(deadline) {
		return workerDownloadTicket{}, errDownloadTicketUnavailable
	}
	return workerDownloadTicket{
		URL: url, SHA256: hex.EncodeToString(digest), SizeBytes: asset.SizeBytes, ExpiresAt: expires.UTC(),
	}, nil
}

// IssueWorkerDownloadTicket 只为当前租约和明确列入任务的活动文件签发短时读取票据。
// MinIO 在票据到期前独立校验签名。撤销任务后，网关会拒绝新票据。
func (h *Handler) IssueWorkerDownloadTicket(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", workerFileCacheControl)
	task, ok := workerruntime.TaskCapabilityFromContext(r.Context())
	if !ok || task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.After(time.Now()) {
		httpx.Error(w, r, http.StatusForbidden, "worker_scope_forbidden", "a current worker task capability is required")
		return
	}
	id := r.PathValue("fileId")
	ticket, err := h.downloads.issueWorkerDownloadTicket(r.Context(), mustUser(r), id, *task.LeaseExpiresAt)
	switch {
	case errors.Is(err, errDownloadTicketUnavailable):
		httpx.Error(w, r, http.StatusNotImplemented, "file_download_ticket_unavailable", "file download ticket is unavailable")
	case errors.Is(err, ErrStorageFailure):
		httpx.Error(w, r, http.StatusBadGateway, "file_download_ticket_failed", "failed to issue a file download ticket")
	case err != nil:
		WriteDownloadError(w, r, err)
	default:
		// 只审计授权签发，不记录可直接访问对象的 URL，也不把签发记成已下载。
		h.auditAction(r, "file.download_ticket_issued", "file_asset", id, "issue temporary worker file download ticket")
		httpx.JSON(w, http.StatusOK, ticket)
	}
}

package segment

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/binaryresourcehttp"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	submissionpkg "edugrade-enterprise/services/api-gateway/internal/submission"
)

type Handler struct {
	store       Store
	submissions submissionpkg.Store
	audit       auth.Store
	images      *ImageService
}

func NewHandler(store Store, submissions submissionpkg.Store, audit auth.Store, fileStore files.Store, objects files.ObjectStorage) *Handler {
	return &Handler{store: store, submissions: submissions, audit: audit,
		images: NewImageService(store, submissions, fileStore, objects)}
}

// LegacyGenerateGone 仅为已授权答卷提供当前考试的采集入口，不再创建题块或写入生成审计。
func (h *Handler) LegacyGenerateGone(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	sub, err := h.submissions.Get(r.Context(), user.TenantID, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, submissionpkg.ErrNotFound) {
			writeStoreError(w, r, ErrNotFound)
			return
		}
		writeStoreError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Deprecation", "true")
	w.Header().Set("Link", fmt.Sprintf(`</api/v1/exams/%s/capture-batches>; rel="successor-version"`, sub.ExamID))
	httpx.Error(w, r, http.StatusGone, "legacy_segment_generation_retired", "旧切题入口已下线，请使用考试的采集批次配准流程")
}

func (h *Handler) ListBySubmission(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	out, err := h.store.ListBySubmission(r.Context(), user.TenantID, r.PathValue("id"))
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"segments": out})
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input UpdateSegmentInput
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Status != nil {
		status := strings.TrimSpace(*input.Status)
		input.Status = &status
	}
	if input.ReviewNotes != nil {
		notes := strings.TrimSpace(*input.ReviewNotes)
		input.ReviewNotes = &notes
	}
	out, err := h.store.Update(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	h.auditAction(r, "segment.updated", "answer_segment", out.ID, "update answer segment")
	httpx.JSON(w, http.StatusOK, map[string]any{"segment": out})
}

func (h *Handler) GetEvidence(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	evidence, err := h.store.GetEvidence(r.Context(), user.TenantID, r.PathValue("id"))
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	if evidence.ProcessingStatus != "completed" || evidence.RegistrationStatus != "completed" || evidence.CropFileAssetID == "" || evidence.CropSHA256 == "" {
		writeStoreError(w, r, ErrEvidenceUnavailable)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"evidence": evidence})
}

func (h *Handler) GetImage(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	resource, err := h.images.ReadCropImage(r.Context(), user.TenantID, r.PathValue("id"))
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	binaryresourcehttp.Serve(w, r, resource, h.audit)
}

// GetPageImage 返回已获授权答案分段所属的完整答题卡页面。
// 公开调用方绝不提供提交或文件 ID，因此成绩发布边界仍是授权来源。
func (h *Handler) GetPageImage(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	resource, err := h.images.ReadPageImage(r.Context(), user.TenantID, r.PathValue("id"))
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	binaryresourcehttp.Serve(w, r, resource, h.audit)
}
func decodeJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	if err := json.NewDecoder(r.Body).Decode(target); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_request", "invalid json body")
		return false
	}
	return true
}

func writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	// 将领域错误稳定映射为客户端可处理的状态码；底层数据库错误不泄露细节。
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.Error(w, r, http.StatusNotFound, "answer_segment_not_found", "answer segment not found")
	case errors.Is(err, ErrInvalidInput):
		httpx.Error(w, r, http.StatusBadRequest, "invalid_answer_segment", "answer segment input is invalid")
	case errors.Is(err, ErrEvidenceUnavailable):
		httpx.Error(w, r, http.StatusConflict, "answer_segment_evidence_unavailable", "answer segment image is not active grading evidence")
	default:
		httpx.Error(w, r, http.StatusInternalServerError, "answer_segment_operation_failed", "answer segment operation failed")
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

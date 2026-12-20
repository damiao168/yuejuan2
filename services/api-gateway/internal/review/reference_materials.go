package review

import (
	"bytes"
	"context"
	"io"
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/binaryresource"
	"edugrade-enterprise/services/api-gateway/internal/binaryresourcehttp"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/paper"
)

func (h *Handler) WithReferenceMaterials(s *paper.ReferenceMaterialsService) *Handler {
	h.referenceMaterials = s
	return h
}
func (h *Handler) GetReferenceMaterials(w http.ResponseWriter, r *http.Request) {
	h.serveReferenceMaterials(w, r, false)
}
func (h *Handler) GetReferenceMaterialImage(w http.ResponseWriter, r *http.Request) {
	h.serveReferenceMaterials(w, r, true)
}
func (h *Handler) serveReferenceMaterials(w http.ResponseWriter, r *http.Request, image bool) {
	user := mustUser(r)
	if !h.authorizeTaskWorker(w, r, user) {
		return
	}
	if h.referenceMaterials == nil {
		httpx.Error(w, r, 503, "reference_material_unavailable", "参考材料服务尚未配置")
		return
	}
	contextStore, ok := h.store.(TaskContextStore)
	if !ok {
		writeStoreError(w, r, ErrNotFound)
		return
	}
	value, err := contextStore.GetTaskContext(r.Context(), user.TenantID, r.PathValue("id"))
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	task, err := h.store.GetTask(r.Context(), user.TenantID, r.PathValue("id"))
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	if image {
		image, err := h.referenceMaterials.ReadFrozenImage(r.Context(), user.TenantID, task.ExamID, task.QuestionID, value.QuestionSnapshot.ID, r.PathValue("itemId"))
		if err != nil {
			httpx.Error(w, r, 409, "reference_material_unavailable", "冻结参考图当前不可用，人工阅卷可继续")
			return
		}
		// 题库复用可以跨考试共享同一派生文件。按当前任务归属审计，避免将本次读取计入来源考试。
		resource := binaryresource.Resource{
			ContentType: "image/png", Size: int64(len(image.Data)),
			CacheControl: "private, no-store",
			Open: func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(image.Data)), nil
			},
			AuditAction: "review.reference_image_viewed", AuditTargetType: "review_task",
			AuditTargetID: task.ID, AuditReason: "view frozen exam reference image " + image.Item.ID,
		}
		// 只分流本人获派任务核验通过的标准参考图。管理调阅和无法确认来源的图使用强审计。
		if image.StandardExamReference && canLogRoutineTaskImage(user, task) {
			resource.AuditMode = binaryresource.AuditModeAccessLog
		}
		binaryresourcehttp.Serve(w, r, resource, h.audit)
		return
	}
	materials, err := h.referenceMaterials.ForSnapshot(r.Context(), user.TenantID, task.ExamID, task.QuestionID, value.QuestionSnapshot.ID)
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	for i := range materials.Items {
		materials.Items[i].Source.Name = ""
		materials.Items[i].Source.PageRef = ""
	}
	httpx.JSON(w, 200, map[string]any{"materials": materials})
}

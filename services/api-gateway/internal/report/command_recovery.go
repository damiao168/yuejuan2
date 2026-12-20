package report

import (
	"context"
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

func (s *PostgresStore) RecoverCommand(ctx context.Context, tenant, actor, id string) (commandreceipt.Receipt, error) {
	return commandreceipt.Recover(ctx, s.db, tenant, actor, id, "report.")
}
func (s *MemoryStore) RecoverCommand(ctx context.Context, tenant, actor, id string) (commandreceipt.Receipt, error) {
	return s.receipts.Recover(ctx, tenant, actor, id)
}

// RecoverCommand 返回当前操作者的命令状态。成功回执含原 CSV，须按回执保存的考试重新检查管理权限。
func (h *Handler) RecoverCommand(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	result, err := h.store.RecoverCommand(r.Context(), user.TenantID, user.ID, r.PathValue("commandId"))
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	if result.Status == "succeeded" && !h.canRecoverExport(r.Context(), user, result.TargetID) {
		writeStoreError(w, r, ErrForbidden)
		return
	}
	w.Header().Set(httpx.CommandIDHeader, result.CommandID)
	w.Header().Set(httpx.OperationOutcomeHeader, result.Status)
	if result.Status == "processing" {
		w.Header().Set("Retry-After", "2")
	}
	httpx.JSON(w, http.StatusOK, result)
}

func (h *Handler) canRecoverExport(ctx context.Context, user auth.User, examID string) bool {
	scope, ok := auth.AccessScopeFromContext(ctx)
	resolver, supported := h.audit.(auth.ResourceBoundaryResolver)
	if !ok || !supported || examID == "" || scope.ActorID != user.ID || scope.TenantID != user.TenantID {
		return false
	}
	boundary, err := resolver.ResolveResourceBoundary(ctx, scope, "exam", examID)
	return err == nil && auth.AllowsManagedResourceBoundary(scope, boundary)
}

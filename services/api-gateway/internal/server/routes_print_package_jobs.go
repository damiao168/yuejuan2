package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/exportjob"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

type printPackageJobHandler struct {
	jobs    *exportjob.PostgresStore
	capture *capture.PostgresStore
	audits  auth.Store
	objects files.ObjectStorage
}

func registerPrintPackageJobRoutes(mux *http.ServeMux, ctx routerContext) {
	if ctx.modules.PrintPackages == nil {
		return
	}
	mux.Handle("POST /api/v1/answer-sheet-print-batches/{id}/package-jobs", ctx.guards.requirePrintPackageJobSubmit(ctx.modules.PrintPackages.submit))
	mux.Handle("GET /api/v1/answer-sheet-print-batches/{id}/package-jobs/{exportId}", ctx.guards.requirePrintPackageJobRead(ctx.modules.PrintPackages.status))
	mux.Handle("GET /api/v1/answer-sheet-print-batches/{id}/package-jobs/{exportId}/download", ctx.guards.requirePrintPackageJobRead(ctx.modules.PrintPackages.download))
}

func (g routerGuards) requirePrintPackageJobSubmit(handler http.HandlerFunc) http.Handler {
	return g.requireAuth(auth.RequirePermission(permissionExamManage)(handler))
}

func (g routerGuards) requirePrintPackageJobRead(handler http.HandlerFunc) http.Handler {
	// 状态与下载均含管理型数据，普通的考试读取范围不能访问签发材料。
	return g.requireAuth(auth.RequirePermission(permissionExamManage)(auth.RequireManagedRequestResourceBoundary(g.resourceResolver)(handler)))
}

func (h *printPackageJobHandler) submit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, batchID, ok := currentPrintPackageOwner(w, r)
	if !ok {
		return
	}
	info, err := h.capture.GetStudentPrintArtifactInfo(r.Context(), owner.TenantID, batchID)
	if err != nil {
		writePrintJobError(w, r, err)
		return
	}
	if info.PageCount <= capture.MaxSynchronousPrintPackagePages {
		httpx.JSON(w, http.StatusOK, map[string]any{"status": "inline", "page_count": info.PageCount})
		return
	}
	params, err := json.Marshal(info.Input)
	if err != nil {
		writePrintJobError(w, r, err)
		return
	}
	// 按当前台账和账号合并重复提交，不使用可重放任意旧响应的通用命令收据。
	job, err := h.jobs.EnqueuePrintPackage(r.Context(), owner, info.ExamID, info.Input.LedgerSHA256, params)
	if err != nil {
		writePrintJobError(w, r, err)
		return
	}
	writePrintJobReceipt(w, http.StatusAccepted, batchID, job)
}

func (h *printPackageJobHandler) status(w http.ResponseWriter, r *http.Request) {
	if batchID, job, ok := h.ownedJob(w, r); ok {
		writePrintJobReceipt(w, http.StatusOK, batchID, job)
	}
}

func (h *printPackageJobHandler) download(w http.ResponseWriter, r *http.Request) {
	batchID, job, ok := h.ownedJob(w, r)
	if !ok {
		return
	}
	if job.Status == "expired" {
		httpx.Error(w, r, http.StatusGone, "print_package_expired", "打印包已过期，请重新生成")
		return
	}
	if job.Status != workerruntime.StatusSucceeded || job.Artifact == nil {
		httpx.Error(w, r, http.StatusConflict, "print_package_not_ready", "打印包尚未就绪")
		return
	}
	servePrivateExport(w, r, h.objects, h.audits, job, "edugrade-answer-sheets-"+batchID+".pdf", "无法读取打印包",
		auth.AuditEvent{Action: "answer_sheet_print_batch.package_downloaded", TargetType: "answer_sheet_print_batch", TargetID: batchID,
			Reason: "download controlled answer sheet package"})
}

func (h *printPackageJobHandler) ownedJob(w http.ResponseWriter, r *http.Request) (string, exportjob.Job, bool) {
	w.Header().Set("Cache-Control", "no-store")
	owner, batchID, ok := currentPrintPackageOwner(w, r)
	if !ok {
		return "", exportjob.Job{}, false
	}
	job, err := h.jobs.Get(r.Context(), owner, r.PathValue("exportId"))
	var saved capture.StudentPrintArtifactInput
	if err == nil && (job.Kind != exportjob.KindPrintPackage || json.Unmarshal(job.Parameters, &saved) != nil || saved.PrintBatchID != batchID) {
		err = exportjob.ErrNotFound
	}
	if err == nil {
		var current capture.StudentPrintArtifactInfo
		current, err = h.capture.GetStudentPrintArtifactInfo(r.Context(), owner.TenantID, batchID)
		// 下载前重新查台账。已扫描、作废或版本变更的批次不能读取此前生成的对象。
		if err == nil && (saved != current.Input || job.ExamID != current.ExamID ||
			job.Artifact != nil && job.Artifact.RowCount != int64(current.PageCount)) {
			err = capture.ErrInvalidTransition
		}
	}
	if err != nil {
		writePrintJobError(w, r, err)
		return "", exportjob.Job{}, false
	}
	return batchID, job, true
}

func currentPrintPackageOwner(w http.ResponseWriter, r *http.Request) (exportjob.Owner, string, bool) {
	user, authenticated := auth.UserFromContext(r.Context())
	scope, scoped := auth.AccessScopeFromContext(r.Context())
	if !authenticated || !scoped || user.ID != scope.ActorID || user.TenantID != scope.TenantID {
		httpx.Error(w, r, http.StatusForbidden, "access_scope_forbidden", "当前账号没有打印包权限")
		return exportjob.Owner{}, "", false
	}
	batchID, err := uuid.Parse(r.PathValue("id"))
	if err != nil || batchID == uuid.Nil {
		writePrintJobError(w, r, exportjob.ErrInvalidInput)
		return exportjob.Owner{}, "", false
	}
	id := batchID.String()
	digest := sha256.Sum256([]byte("print-package:" + id))
	return exportjob.Owner{TenantID: user.TenantID, ActorID: user.ID, AuthorizationHash: hex.EncodeToString(digest[:])}, id, true
}

func (h *printPackageJobHandler) render(ctx context.Context, job exportjob.Job, out io.Writer) (int64, error) {
	var input capture.StudentPrintArtifactInput
	if job.Kind != exportjob.KindPrintPackage || json.Unmarshal(job.Parameters, &input) != nil {
		return 0, exportjob.ErrInvalidInput
	}
	pages, err := h.capture.WriteStudentPrintArtifact(db.WithTenant(ctx, job.Owner.TenantID), out, job.Owner.TenantID, job.ExamID, input)
	if errors.Is(err, capture.ErrNotFound) || errors.Is(err, capture.ErrInvalidInput) ||
		errors.Is(err, capture.ErrInvalidTransition) || errors.Is(err, capture.ErrPrintLayoutConfirmationRequired) {
		return 0, errors.Join(exportjob.ErrInvalidInput, err)
	}
	return pages, err
}

func writePrintJobReceipt(w http.ResponseWriter, status int, batchID string, job exportjob.Job) {
	httpx.JSON(w, status, job.Receipt("/api/v1/answer-sheet-print-batches/"+batchID+"/package-jobs/"+job.ID+"/download"))
}

func writePrintJobError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, exportjob.ErrNotFound), errors.Is(err, capture.ErrNotFound):
		httpx.Error(w, r, http.StatusNotFound, "print_package_job_not_found", "打印包任务不存在或已不可访问")
	case errors.Is(err, exportjob.ErrInvalidInput), errors.Is(err, capture.ErrInvalidInput):
		httpx.Error(w, r, http.StatusBadRequest, "print_package_job_invalid", "打印包请求无效")
	case errors.Is(err, capture.ErrPrintLayoutConfirmationRequired):
		httpx.Error(w, r, http.StatusConflict, "student_print_layout_confirmation_required", "请先查看原答题卡，并逐页确认可放置二维码的位置。")
	case errors.Is(err, exportjob.ErrConflict), errors.Is(err, capture.ErrInvalidTransition):
		httpx.Error(w, r, http.StatusConflict, "print_package_job_stale", "打印台账已更新，请刷新后重试")
	default:
		httpx.Error(w, r, http.StatusInternalServerError, "print_package_job_failed", "打印包暂不可用")
	}
}

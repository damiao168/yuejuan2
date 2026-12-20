package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/exportjob"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const auditExportPrefix = "/api/v1/audit-log-exports/"

type auditJobStore interface {
	Enqueue(context.Context, exportjob.EnqueueInput) (exportjob.Job, error)
	Get(context.Context, exportjob.Owner, string) (exportjob.Job, error)
}

type auditExportHandler struct {
	jobs    auditJobStore
	auth    *auth.Handler
	audits  auth.Store
	objects files.ObjectStorage
}

func registerAuditExportRoutes(mux *http.ServeMux, ctx routerContext) {
	if ctx.modules.AuditExports == nil {
		return
	}
	// 下单只传递幂等身份，由数据库保存作业。GET 每次重新授权，不经过响应缓存。
	mux.Handle("POST /api/v1/audit-log-exports", ctx.guards.requireAuth(auth.RequirePermission("audit:export")(
		idempotency.CommandIdentity(http.HandlerFunc(ctx.modules.AuditExports.submit)))))
	mux.Handle("GET /api/v1/audit-log-exports/{exportId}", ctx.guards.requireAuditExportAccess(ctx.modules.AuditExports.status))
	mux.Handle("GET /api/v1/audit-log-exports/{exportId}/download", ctx.guards.requireAuditExportAccess(ctx.modules.AuditExports.download))
}

// requireAuditExportAccess 在状态与下载入口保留当前权限，归属与范围在处理器内按作业核验。
func (g routerGuards) requireAuditExportAccess(handler http.HandlerFunc) http.Handler {
	return g.requireAuth(auth.RequirePermission("audit:export")(handler))
}

func (h *auditExportHandler) submit(w http.ResponseWriter, r *http.Request) {
	owner, scope, ok := currentAuditExportOwner(w, r)
	if !ok {
		return
	}
	filter, ok := h.auth.ParseAuditExportFilter(w, r)
	if !ok {
		return
	}
	filter.ScopeMode, filter.SchoolIDs = scope.mode, scope.schools
	params, err := json.Marshal(filter)
	if err != nil {
		writeAuditExportError(w, r, err)
		return
	}
	job, err := h.jobs.Enqueue(r.Context(), exportjob.EnqueueInput{
		Owner: owner, Kind: exportjob.KindAudit, IdempotencyKey: commandreceipt.ID(r.Context()), Parameters: params,
	})
	if err != nil {
		writeAuditExportError(w, r, err)
		return
	}
	writeAuditExportReceipt(w, http.StatusAccepted, job)
}

func (h *auditExportHandler) status(w http.ResponseWriter, r *http.Request) {
	job, ok := h.ownedJob(w, r)
	if ok {
		writeAuditExportReceipt(w, http.StatusOK, job)
	}
}

func (h *auditExportHandler) download(w http.ResponseWriter, r *http.Request) {
	job, ok := h.ownedJob(w, r)
	if !ok {
		return
	}
	if job.Status == "expired" {
		httpx.Error(w, r, http.StatusGone, "audit_export_expired", "审计导出文件已过期")
		return
	}
	if job.Status != workerruntime.StatusSucceeded || job.Artifact == nil {
		httpx.Error(w, r, http.StatusConflict, "audit_export_not_ready", "审计导出文件尚未就绪")
		return
	}
	servePrivateExport(w, r, h.objects, h.audits, job, "audit-logs.csv", "无法读取审计导出文件",
		auth.AuditEvent{Action: "audit.exported", TargetType: "audit_log", TargetID: job.ID, Reason: "download asynchronous audit log export"})
}

func (h *auditExportHandler) ownedJob(w http.ResponseWriter, r *http.Request) (exportjob.Job, bool) {
	w.Header().Set("Cache-Control", "no-store")
	owner, _, ok := currentAuditExportOwner(w, r)
	if !ok {
		return exportjob.Job{}, false
	}
	job, err := h.jobs.Get(r.Context(), owner, r.PathValue("exportId"))
	if err == nil && job.Kind != exportjob.KindAudit {
		err = exportjob.ErrNotFound
	}
	if err != nil {
		writeAuditExportError(w, r, err)
	}
	return job, err == nil
}

type auditExportScope struct {
	mode    string
	schools []string
}

func (s auditExportScope) hash() string {
	hash := sha256.Sum256([]byte(s.mode + "\n" + strings.Join(s.schools, "\n")))
	return hex.EncodeToString(hash[:])
}

func currentAuditExportOwner(w http.ResponseWriter, r *http.Request) (exportjob.Owner, auditExportScope, bool) {
	user, authenticated := auth.UserFromContext(r.Context())
	scope, scoped := auth.AccessScopeFromContext(r.Context())
	current := auditExportScope{mode: scope.QueryMode()}
	if current.mode == "school" {
		current.schools = scope.ManagedSchoolIDs()
		slices.Sort(current.schools)
	}
	if !authenticated || !scoped || scope.TenantID != user.TenantID || scope.ActorID != user.ID ||
		!allowedAuditScope(current) {
		httpx.Error(w, r, http.StatusForbidden, "access_scope_forbidden", "当前账号没有审计导出数据权限")
		return exportjob.Owner{}, auditExportScope{}, false
	}
	return exportjob.Owner{TenantID: user.TenantID, ActorID: user.ID, AuthorizationHash: current.hash()}, current, true
}

func allowedAuditScope(scope auditExportScope) bool {
	return scope.mode == "platform" || scope.mode == "tenant" || (scope.mode == "school" && len(scope.schools) > 0)
}

func (h *auditExportHandler) render(ctx context.Context, job exportjob.Job, out io.Writer) (int64, error) {
	var filter auth.AuditFilter
	if job.Kind != exportjob.KindAudit || json.Unmarshal(job.Parameters, &filter) != nil || job.SnapshotAt.IsZero() {
		return 0, exportjob.ErrInvalidInput
	}
	// 工作器只读取下单时提交的服务端范围，不能用默认空范围扩大导出。
	scope := auditExportScope{mode: filter.ScopeMode, schools: filter.SchoolIDs}
	if !allowedAuditScope(scope) || scope.hash() != job.Owner.AuthorizationHash {
		return 0, exportjob.ErrInvalidInput
	}
	if filter.CreatedTo.IsZero() || filter.CreatedTo.After(job.SnapshotAt) {
		filter.CreatedTo = job.SnapshotAt
	}
	watermark := auth.AuditExportWatermark(job.Owner.TenantID, job.Owner.ActorID, job.SnapshotAt)
	rows, err := auth.WriteAuditCSV(db.WithTenant(ctx, job.Owner.TenantID), h.audits, out,
		job.Owner.TenantID, filter, watermark, auth.MaxAsyncAuditRows)
	if errors.Is(err, auth.ErrAuditExportTooLarge) {
		return 0, errors.Join(exportjob.ErrInvalidInput, err)
	}
	return rows, err
}

func writeAuditExportReceipt(w http.ResponseWriter, status int, job exportjob.Job) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, status, job.Receipt(auditExportPrefix+job.ID+"/download"))
}

func writeAuditExportError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, exportjob.ErrNotFound):
		httpx.Error(w, r, http.StatusNotFound, "audit_export_not_found", "审计导出任务不存在或已不可访问")
	case errors.Is(err, exportjob.ErrInvalidInput):
		httpx.Error(w, r, http.StatusBadRequest, "audit_export_invalid", "审计导出参数不正确")
	case errors.Is(err, exportjob.ErrConflict):
		httpx.Error(w, r, http.StatusConflict, "audit_export_conflict", "审计导出命令或产物冲突")
	default:
		httpx.Error(w, r, http.StatusInternalServerError, "audit_export_failed", "审计导出暂不可用")
	}
}

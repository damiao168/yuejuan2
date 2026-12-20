package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/binaryresource"
	"edugrade-enterprise/services/api-gateway/internal/binaryresourcehttp"
	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/exportjob"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/report"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

type reportExportHandler struct {
	jobs    *exportjob.PostgresStore
	reports *report.PostgresStore
	audits  auth.Store
	objects files.ObjectStorage
}

func registerReportExportRoutes(mux *http.ServeMux, ctx routerContext) {
	if ctx.modules.ReportExports == nil {
		return
	}
	mux.Handle("POST /api/v1/exams/{examId}/report-exports", ctx.guards.requireReportExportSubmit(ctx.modules.ReportExports.submit))
	mux.Handle("GET /api/v1/exams/{examId}/report-exports/{exportId}", ctx.guards.requireReportExportRead(ctx.modules.ReportExports.status))
	mux.Handle("GET /api/v1/exams/{examId}/report-exports/{exportId}/download", ctx.guards.requireReportExportRead(ctx.modules.ReportExports.download))
}

func (g routerGuards) requireReportExportSubmit(handler http.HandlerFunc) http.Handler {
	// 普通资源边界对 POST 执行考试管理与归档检查。作业表负责幂等，不缓存 HTTP 正文。
	return g.requireAuth(auth.RequirePermission("report:export")(idempotency.CommandIdentity(handler)))
}

func (g routerGuards) requireReportExportRead(handler http.HandlerFunc) http.Handler {
	// 教师的教学读取范围不能作为导出下载授权，状态页也按当前考试管理权限检查。
	return g.requireAuth(auth.RequirePermission("report:export")(auth.RequireManagedRequestResourceBoundary(g.resourceResolver)(handler)))
}

func (h *reportExportHandler) submit(w http.ResponseWriter, r *http.Request) {
	owner, examID, ok := currentReportExportOwner(w, r)
	if !ok {
		return
	}
	job, err := h.jobs.EnqueueExamReport(r.Context(), owner, examID, commandreceipt.ID(r.Context()),
		func(ctx context.Context, tx *sql.Tx) (json.RawMessage, error) {
			snapshot, err := h.reports.CaptureExportSnapshotTx(ctx, tx, owner.TenantID, examID)
			if err != nil {
				return nil, err
			}
			return json.Marshal(snapshot)
		})
	if err != nil {
		writeReportExportError(w, r, err)
		return
	}
	writeReportExportReceipt(w, http.StatusAccepted, job)
}

func (h *reportExportHandler) status(w http.ResponseWriter, r *http.Request) {
	if job, ok := h.ownedJob(w, r); ok {
		writeReportExportReceipt(w, http.StatusOK, job)
	}
}

func (h *reportExportHandler) download(w http.ResponseWriter, r *http.Request) {
	job, ok := h.ownedJob(w, r)
	if !ok {
		return
	}
	if job.Status == "expired" {
		httpx.Error(w, r, http.StatusGone, "report_export_expired", "考试报表已过期")
		return
	}
	if job.Status != workerruntime.StatusSucceeded || job.Artifact == nil {
		httpx.Error(w, r, http.StatusConflict, "report_export_not_ready", "考试报表尚未就绪")
		return
	}
	servePrivateExport(w, r, h.objects, h.audits, job, "exam-"+job.ExamID+"-report.csv", "无法读取考试报表",
		auth.AuditEvent{Action: "report.exported", TargetType: "exam", TargetID: job.ExamID, Reason: "download asynchronous exam report"})
}

func (h *reportExportHandler) ownedJob(w http.ResponseWriter, r *http.Request) (exportjob.Job, bool) {
	w.Header().Set("Cache-Control", "no-store")
	owner, examID, ok := currentReportExportOwner(w, r)
	if !ok {
		return exportjob.Job{}, false
	}
	job, err := h.jobs.Get(r.Context(), owner, r.PathValue("exportId"))
	if err == nil && (job.Kind != exportjob.KindExamReport || job.ExamID != examID) {
		err = exportjob.ErrNotFound
	}
	if err != nil {
		writeReportExportError(w, r, err)
	}
	return job, err == nil
}

func currentReportExportOwner(w http.ResponseWriter, r *http.Request) (exportjob.Owner, string, bool) {
	user, authenticated := auth.UserFromContext(r.Context())
	scope, scoped := auth.AccessScopeFromContext(r.Context())
	if !authenticated || !scoped || user.ID != scope.ActorID || user.TenantID != scope.TenantID {
		httpx.Error(w, r, http.StatusForbidden, "access_scope_forbidden", "当前账号没有考试报表导出权限")
		return exportjob.Owner{}, "", false
	}
	exam, err := uuid.Parse(r.PathValue("examId"))
	if err != nil || exam == uuid.Nil {
		writeReportExportError(w, r, exportjob.ErrInvalidInput)
		return exportjob.Owner{}, "", false
	}
	examID := exam.String()
	// 考试归属和当前管理权已由路由核对，指纹只绑定具体考试，避免无关学校的角色变动改变作业身份。
	return exportjob.Owner{TenantID: user.TenantID, ActorID: user.ID, AuthorizationHash: reportExportHash(examID)}, examID, true
}

func reportExportHash(examID string) string {
	sum := sha256.Sum256([]byte("exam-report:" + examID))
	return hex.EncodeToString(sum[:])
}

func (h *reportExportHandler) render(ctx context.Context, job exportjob.Job, out io.Writer) (int64, error) {
	var snapshot report.ExportSnapshot
	if job.Kind != exportjob.KindExamReport || job.Owner.AuthorizationHash != reportExportHash(job.ExamID) ||
		json.Unmarshal(job.Parameters, &snapshot) != nil {
		return 0, exportjob.ErrInvalidInput
	}
	rows, err := h.reports.WriteExportCSV(db.WithTenant(ctx, job.Owner.TenantID), out, job.Owner.TenantID,
		job.ExamID, job.Owner.ActorID, snapshot)
	if errors.Is(err, report.ErrNotFound) || errors.Is(err, report.ErrInvalidInput) {
		return 0, errors.Join(exportjob.ErrInvalidInput, err)
	}
	return rows, err
}

func writeReportExportReceipt(w http.ResponseWriter, status int, job exportjob.Job) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, status, job.Receipt("/api/v1/exams/"+job.ExamID+"/report-exports/"+job.ID+"/download"))
}

func writeReportExportError(w http.ResponseWriter, r *http.Request, err error) {
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case errors.Is(err, exportjob.ErrNotFound), errors.Is(err, report.ErrNotFound):
		httpx.Error(w, r, http.StatusNotFound, "report_export_not_found", "考试报表任务不存在或已不可访问")
	case errors.Is(err, exportjob.ErrInvalidInput), errors.Is(err, report.ErrInvalidInput):
		httpx.Error(w, r, http.StatusBadRequest, "report_export_invalid", "考试报表导出参数不正确")
	case errors.Is(err, exportjob.ErrConflict):
		httpx.Error(w, r, http.StatusConflict, "report_export_conflict", "考试报表导出命令或产物冲突")
	default:
		httpx.Error(w, r, http.StatusInternalServerError, "report_export_failed", "考试报表导出暂不可用")
	}
}

// servePrivateExport 只接收已经重新授权并完成的作业，复用已有私有流传输、摘要响应与审计。
func servePrivateExport(w http.ResponseWriter, r *http.Request, objects files.ObjectStorage, recorder auth.AuditRecorder,
	job exportjob.Job, filename, failureMessage string, event auth.AuditEvent) {
	resource, ok := privateExportResource(w, r, objects, job, `attachment; filename="`+filename+`"`, failureMessage)
	if !ok {
		return
	}
	resource.AuditAction, resource.AuditTargetType, resource.AuditTargetID, resource.AuditReason =
		event.Action, event.TargetType, event.TargetID, event.Reason
	binaryresourcehttp.Serve(w, r, resource, recorder)
}

func privateExportResource(w http.ResponseWriter, r *http.Request, objects files.ObjectStorage, job exportjob.Job,
	disposition, failureMessage string) (binaryresource.Resource, bool) {
	artifact := *job.Artifact
	digest, err := hex.DecodeString(artifact.SHA256)
	if err != nil || len(digest) != sha256.Size {
		httpx.Error(w, r, http.StatusBadGateway, "export_artifact_invalid", failureMessage)
		return binaryresource.Resource{}, false
	}
	return binaryresource.Resource{
		ContentType: job.ArtifactContentType(), Size: artifact.SizeBytes,
		Disposition: disposition, ContentDigest: "sha-256=:" + base64.StdEncoding.EncodeToString(digest) + ":",
		CacheControl: "private, no-store", ETag: `"sha256-` + artifact.SHA256 + `"`, AllowHead: true, OpenErrorMessage: failureMessage,
		Open: func(ctx context.Context) (io.ReadCloser, error) {
			return objects.Get(ctx, artifact.StorageBucket, job.ArtifactObjectKey(artifact.FileID))
		},
	}, true
}

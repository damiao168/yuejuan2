package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/binaryresourcehttp"
	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/exportjob"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/scorerelease"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

type formalScoreExportHandler struct {
	jobs    *exportjob.PostgresStore
	scores  *scorerelease.PostgresStore
	audits  auth.AuditRecorder
	objects files.ObjectStorage
}

func registerFormalScoreExportRoutes(mux *http.ServeMux, ctx routerContext) {
	if ctx.modules.FormalScoreExports == nil {
		return
	}
	mux.Handle("POST /api/v1/exams/{examId}/score-release-exports", ctx.guards.requireFormalScoreExportSubmit(ctx.modules.FormalScoreExports.submit))
	mux.Handle("GET /api/v1/exams/{examId}/score-release-exports/{exportId}", ctx.guards.requireFormalScoreExport(http.HandlerFunc(ctx.modules.FormalScoreExports.status)))
	mux.Handle("GET /api/v1/exams/{examId}/score-release-exports/{exportId}/download", ctx.guards.requireFormalScoreExport(http.HandlerFunc(ctx.modules.FormalScoreExports.download)))
}

func (g routerGuards) requireFormalScoreExportSubmit(handler http.HandlerFunc) http.Handler {
	// 作业表保存幂等键和发布版本，重放时重新检查访问范围。
	return g.requireFormalScoreExport(idempotency.CommandIdentity(handler))
}

func (g routerGuards) requireFormalScoreExport(next http.Handler) http.Handler {
	// 状态与下载都包含正式成绩资料，每次请求都查验当前管理范围。
	return g.requireAuth(auth.RequireManagedRequestResourceBoundary(g.resourceResolver)(
		auth.RequirePermission(permissionScoreManage)(next)))
}

func (h *formalScoreExportHandler) submit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, examID, scope, ok := formalScoreExportOwner(w, r)
	if !ok {
		return
	}
	job, err := h.jobs.EnqueueFormalScoreWorkbook(r.Context(), owner, examID, commandreceipt.ID(r.Context()),
		func(ctx context.Context, tx *sql.Tx) (json.RawMessage, error) {
			snapshot, err := h.scores.CaptureFormalWorkbookSnapshot(ctx, tx, scope, examID)
			if err != nil {
				return nil, err
			}
			return json.Marshal(snapshot)
		})
	if err == nil {
		_, err = authorizedFormalExportSnapshot(job, examID, scope)
	}
	if err != nil {
		writeFormalScoreExportError(w, r, err)
		return
	}
	writeFormalScoreExportReceipt(w, http.StatusAccepted, job)
}

func (h *formalScoreExportHandler) status(w http.ResponseWriter, r *http.Request) {
	if job, _, ok := h.ownedJob(w, r); ok {
		writeFormalScoreExportReceipt(w, http.StatusOK, job)
	}
}

func (h *formalScoreExportHandler) download(w http.ResponseWriter, r *http.Request) {
	job, snapshot, ok := h.ownedJob(w, r)
	if !ok {
		return
	}
	if job.Status == "expired" {
		httpx.Error(w, r, http.StatusGone, "formal_export_expired", "正式成绩表已过期")
		return
	}
	if job.Status != workerruntime.StatusSucceeded || job.Artifact == nil {
		httpx.Error(w, r, http.StatusConflict, "formal_export_not_ready", "正式成绩表尚未就绪")
		return
	}
	resource, ok := privateExportResource(w, r, h.objects, job, snapshot.TeacherWorkbookDisposition(), "无法读取正式成绩表")
	if !ok {
		return
	}
	// 下载沿用旧正式导出的审计前置条件。HEAD 和条件命中不发送对象，也不产生导出审计。
	resource.BeforeBody = func(ctx context.Context) error {
		if h.audits == nil {
			return errors.New("formal export audit unavailable")
		}
		err := h.audits.Audit(ctx, auth.AuditEvent{
			TenantID: job.Owner.TenantID, ActorID: job.Owner.ActorID, Action: "score_release.formal_exported", TargetType: "exam", TargetID: job.ExamID,
			AfterValue: snapshot.AuditValues(job.ID, job.Artifact.SHA256, job.Artifact.RowCount),
			Reason:     "下载已发布的正式成绩表", IPAddress: httpx.ClientIP(r), UserAgent: r.UserAgent(), RequestID: logger.RequestID(ctx),
		})
		if err == nil {
			w.Header().Set("X-EduGrade-Content-SHA256", job.Artifact.SHA256)
			w.Header().Set("X-EduGrade-Watermark", "EduGrade published sha256="+job.Artifact.SHA256)
		}
		return err
	}
	binaryresourcehttp.Serve(w, r, resource, nil)
}

func (h *formalScoreExportHandler) ownedJob(w http.ResponseWriter, r *http.Request) (exportjob.Job, scorerelease.FormalWorkbookSnapshot, bool) {
	w.Header().Set("Cache-Control", "no-store")
	owner, examID, scope, ok := formalScoreExportOwner(w, r)
	if !ok {
		return exportjob.Job{}, scorerelease.FormalWorkbookSnapshot{}, false
	}
	job, err := h.jobs.Get(r.Context(), owner, r.PathValue("exportId"))
	var snapshot scorerelease.FormalWorkbookSnapshot
	if err == nil {
		snapshot, err = authorizedFormalExportSnapshot(job, examID, scope)
	}
	if err != nil {
		writeFormalScoreExportError(w, r, err)
	}
	return job, snapshot, err == nil
}

func formalScoreExportOwner(w http.ResponseWriter, r *http.Request) (exportjob.Owner, string, auth.AccessScope, bool) {
	user, authenticated := auth.UserFromContext(r.Context())
	scope, scoped := auth.AccessScopeFromContext(r.Context())
	if !authenticated || !scoped || user.ID != scope.ActorID || user.TenantID != scope.TenantID {
		writeFormalScoreExportError(w, r, scorerelease.ErrForbidden)
		return exportjob.Owner{}, "", auth.AccessScope{}, false
	}
	exam, err := uuid.Parse(r.PathValue("examId"))
	if err != nil || exam == uuid.Nil {
		writeFormalScoreExportError(w, r, exportjob.ErrInvalidInput)
		return exportjob.Owner{}, "", auth.AccessScope{}, false
	}
	examID := exam.String()
	return exportjob.Owner{TenantID: user.TenantID, ActorID: user.ID, AuthorizationHash: formalScoreExportHash(examID)}, examID, scope, true
}

func formalScoreExportHash(examID string) string {
	sum := sha256.Sum256([]byte("formal-score-workbook:" + examID))
	return hex.EncodeToString(sum[:])
}

func decodeFormalScoreExportSnapshot(job exportjob.Job) (scorerelease.FormalWorkbookSnapshot, error) {
	var snapshot scorerelease.FormalWorkbookSnapshot
	if job.Kind != exportjob.KindFormalScoreWorkbook || job.Owner.AuthorizationHash != formalScoreExportHash(job.ExamID) ||
		json.Unmarshal(job.Parameters, &snapshot) != nil || !snapshot.ValidFor(job.ExamID) {
		return scorerelease.FormalWorkbookSnapshot{}, exportjob.ErrInvalidInput
	}
	return snapshot, nil
}

func authorizedFormalExportSnapshot(job exportjob.Job, examID string, scope auth.AccessScope) (scorerelease.FormalWorkbookSnapshot, error) {
	if job.Kind != exportjob.KindFormalScoreWorkbook || job.ExamID != examID {
		return scorerelease.FormalWorkbookSnapshot{}, exportjob.ErrNotFound
	}
	snapshot, err := decodeFormalScoreExportSnapshot(job)
	if err != nil {
		return scorerelease.FormalWorkbookSnapshot{}, err
	}
	if !scope.ManagesSchool(snapshot.SchoolID) {
		return scorerelease.FormalWorkbookSnapshot{}, scorerelease.ErrForbidden
	}
	return snapshot, nil
}

func (h *formalScoreExportHandler) render(ctx context.Context, job exportjob.Job, out io.Writer) (int64, error) {
	snapshot, err := decodeFormalScoreExportSnapshot(job)
	if err != nil || job.SnapshotAt.IsZero() {
		return 0, exportjob.ErrInvalidInput
	}
	rows, err := h.scores.WriteFormalWorkbook(db.WithTenant(ctx, job.Owner.TenantID), out, job.Owner.TenantID, job.Owner.ActorID, snapshot, job.SnapshotAt)
	if scorerelease.IsFormalWorkbookInputError(err) {
		return 0, errors.Join(exportjob.ErrInvalidInput, err)
	}
	return rows, err
}

func writeFormalScoreExportReceipt(w http.ResponseWriter, status int, job exportjob.Job) {
	httpx.JSON(w, status, job.Receipt("/api/v1/exams/"+job.ExamID+"/score-release-exports/"+job.ID+"/download"))
}

func writeFormalScoreExportError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, scorerelease.ErrForbidden):
		httpx.Error(w, r, http.StatusForbidden, "formal_export_scope_required", "需要本校完整成绩管理权限")
	case errors.Is(err, exportjob.ErrNotFound), errors.Is(err, scorerelease.ErrNotFound):
		httpx.Error(w, r, http.StatusNotFound, "formal_export_not_found", "正式成绩导出任务不存在或已不可访问")
	case errors.Is(err, exportjob.ErrInvalidInput), errors.Is(err, scorerelease.ErrInvalidInput):
		httpx.Error(w, r, http.StatusBadRequest, "formal_export_invalid", "正式成绩导出参数不正确")
	case errors.Is(err, scorerelease.ErrFormalWorkbookIncomplete):
		httpx.Error(w, r, http.StatusConflict, "formal_export_incomplete", "本场考试尚有学科未正式发布，或缺少冻结名册")
	case errors.Is(err, exportjob.ErrConflict):
		httpx.Error(w, r, http.StatusConflict, "export_conflict", "正式成绩导出命令或产物冲突")
	default:
		httpx.Error(w, r, http.StatusInternalServerError, "formal_export_failed", "正式成绩导出暂不可用")
	}
}

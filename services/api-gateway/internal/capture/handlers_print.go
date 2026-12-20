package capture

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

func (h *Handler) IssueTemplateBarcodes(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	out, err := h.store.IssueTemplateBarcodes(r.Context(), user.TenantID, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "answer_sheet_template.barcodes_issued", "answer_sheet_template", out.TemplateID, "issue controlled page barcodes")
	httpx.JSON(w, http.StatusOK, map[string]any{"barcodes": out})
}

func (h *Handler) IssueStudentBarcodes(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input IssueStudentBarcodesInput
	if !decodeStrict(w, r, &input) {
		return
	}
	out, err := h.store.IssueStudentBarcodes(r.Context(), user.TenantID, r.PathValue("id"), user.ID, input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "answer_sheet_template.student_barcodes_issued", "answer_sheet_template", out.TemplateID, "issue student-bound sheet barcodes")
	httpx.JSON(w, http.StatusOK, map[string]any{"barcodes": out})
}

func (h *Handler) GetStudentPrintContext(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	out, err := h.store.GetStudentPrintContext(r.Context(), user.TenantID, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"print_context": out})
}

func (h *Handler) DownloadStudentPrintSource(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	out, err := h.store.GetStudentPrintSource(r.Context(), user.TenantID, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	extension := map[string]string{"application/pdf": ".pdf", "image/png": ".png", "image/jpeg": ".jpg"}[out.ContentType]
	w.Header().Set("Content-Type", out.ContentType)
	w.Header().Set("Content-Disposition", `inline; filename="edugrade-answer-sheet-source`+extension+`"`)
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(out.Payload)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("ETag", `"`+out.SHA256+`"`)
	w.Header().Set("X-EduGrade-SHA256", "sha256:"+out.SHA256)
	h.auditAction(r, "answer_sheet_template.print_source_downloaded", "answer_sheet_template", r.PathValue("id"), "view verified print source")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out.Payload)
}

func (h *Handler) ConfirmStudentPrintLayout(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input StudentPrintLayout
	if !decodeStrict(w, r, &input) {
		return
	}
	out, err := h.store.ConfirmStudentPrintLayout(r.Context(), user.TenantID, r.PathValue("id"), input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "answer_sheet_print_batch.layout_confirmed", "answer_sheet_print_batch", r.PathValue("id"), "confirm print QR positions")
	httpx.JSON(w, http.StatusOK, map[string]any{"qr_layout": out})
}

func (h *Handler) DownloadStudentPrintPackage(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	ctx := r.Context()
	if store, ok := h.store.(interface {
		GetStudentPrintArtifactInfo(context.Context, string, string) (StudentPrintArtifactInfo, error)
	}); ok {
		info, err := store.GetStudentPrintArtifactInfo(ctx, user.TenantID, r.PathValue("id"))
		if err != nil {
			writeError(w, r, err)
			return
		}
		// 在读取底图和完整条码前分流，旧下载路径也不能在网关渲染大批次。
		if info.PageCount > MaxSynchronousPrintPackagePages {
			w.Header().Set("Cache-Control", "no-store")
			httpx.Error(w, r, http.StatusConflict, "print_package_async_required", "此批次请通过后台生成打印包")
			return
		}
	}
	out, err := h.store.GetStudentPrintPackage(ctx, user.TenantID, r.PathValue("id"))
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	// 先完成临时文件并核对写入结果，再发送长度和摘要，避免发布渲染失败后留下的半份 PDF。
	artifact, err := os.CreateTemp("", "edugrade-print-package-*.pdf")
	if err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, "print_package_failed", "print package could not be rendered")
		return
	}
	cleanupPath := artifact.Name()
	// 支持删除打开文件的系统继续通过句柄读写，进程异常退出也不会留下可按路径读取的打印包。
	// 文件系统拒绝提前删除时，留到关闭句柄后再清理。
	if os.Remove(cleanupPath) == nil {
		cleanupPath = ""
	}
	defer func() {
		_ = artifact.Close()
		if cleanupPath != "" {
			_ = os.Remove(cleanupPath)
		}
	}()
	buffer := bufio.NewWriterSize(artifact, 64<<10)
	size, digest, err := writeStudentPrintPackage(ctx, buffer, out)
	if err == nil {
		err = buffer.Flush()
	}
	if err == nil {
		_, err = artifact.Seek(0, io.SeekStart)
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		var inputErr printPackageInputError
		if errors.As(err, &inputErr) {
			writeError(w, r, err)
			return
		}
		httpx.Error(w, r, http.StatusInternalServerError, "print_package_failed", "print package could not be rendered")
		return
	}
	fileName := fmt.Sprintf("edugrade-answer-sheets-%s.pdf", out.PrintBatchID)
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="`+fileName+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("ETag", `"`+strings.TrimPrefix(digest, "sha256:")+`"`)
	w.Header().Set("X-EduGrade-SHA256", digest)
	w.Header().Set("Cache-Control", "private, no-store")
	h.auditAction(r, "answer_sheet_print_batch.package_downloaded", "answer_sheet_print_batch", out.PrintBatchID, "download controlled answer sheet package")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, artifact)
}

func (h *Handler) RevokeStudentSheet(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input StudentSheetLifecycleInput
	if !decodeStrict(w, r, &input) {
		return
	}
	out, err := h.store.RevokeStudentSheet(
		r.Context(), user.TenantID, r.PathValue("id"), user.ID, input,
	)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "answer_sheet_print_sheet.revoked", "answer_sheet_print_sheet", out.SheetSerial, input.Reason)
	httpx.JSON(w, http.StatusOK, map[string]any{"sheet": out})
}

func (h *Handler) ReprintStudentSheet(w http.ResponseWriter, r *http.Request) {
	user := mustUser(r)
	var input ReprintStudentSheetInput
	if !decodeStrict(w, r, &input) {
		return
	}
	out, err := h.store.ReprintStudentSheet(
		r.Context(), user.TenantID, r.PathValue("id"), user.ID, input,
	)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h.auditAction(r, "answer_sheet_print_sheet.reprinted", "answer_sheet_print_sheet", r.PathValue("id"), input.Reason)
	httpx.JSON(w, http.StatusOK, map[string]any{"barcodes": out})
}

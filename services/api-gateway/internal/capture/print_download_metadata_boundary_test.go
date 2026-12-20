package capture

import (
	"context"
	"net/http"
	"testing"
)

type printDownloadMetadataStore struct {
	Store
	pageCount int
}

func (s printDownloadMetadataStore) GetStudentPrintArtifactInfo(_ context.Context, tenantID, batchID string) (StudentPrintArtifactInfo, error) {
	if tenantID != "tenant" || batchID != "batch" {
		return StudentPrintArtifactInfo{}, ErrNotFound
	}
	return StudentPrintArtifactInfo{PageCount: s.pageCount}, nil
}

func TestStudentPrintDownloadRequiresAsyncBeforeLoadingLargePackage(t *testing.T) {
	trackPrintDownloadTempFiles(t)
	// 故意只提供台账元数据。超限和查不到台账时，下载入口都不能读取完整条码、底图或生成 PDF。
	store := printDownloadMetadataStore{pageCount: MaxSynchronousPrintPackagePages + 1}
	audit := &collectionAuditRecorder{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/answer-sheet-print-batches/{id}/package.pdf", NewHandler(store, nil, nil, nil, audit).DownloadStudentPrintPackage)
	large := captureWorkflowRequest(t, mux, "GET", "/api/v1/answer-sheet-print-batches/batch/package.pdf", "", nil, nil)
	requireCaptureWorkflowError(t, large, http.StatusConflict, "print_package_async_required")
	if large.Header().Get("Cache-Control") != "no-store" || large.Header().Get("X-EduGrade-SHA256") != "" {
		t.Fatalf("async requirement returned invalid artifact headers: %v", large.Header())
	}
	missing := captureWorkflowRequest(t, mux, "GET", "/api/v1/answer-sheet-print-batches/missing/package.pdf", "", nil, nil)
	requireCaptureWorkflowError(t, missing, http.StatusNotFound, "capture_not_found")
	if len(audit.events) != 0 {
		t.Fatalf("metadata rejection recorded a successful download: %+v", audit.events)
	}
}

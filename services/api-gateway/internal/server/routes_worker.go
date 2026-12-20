package server

import (
	"net/http"
)

// worker 回调先验证执行权限，再按 sourceType、路径参数或 payload 绑定持久化任务，防止跨任务写回结果。
func registerWorkerRoutes(mux *http.ServeMux, ctx routerContext) {
	// 此回调在 handler 内验证仅授权一份 run/permit 的签名凭据，不接受普通教师或通用 worker 身份扩大授权。
	mux.HandleFunc("POST /api/v1/internal/subjective-grading/runs/{runId}/material-permits/{permitId}/record", ctx.modules.Grading.MaterialReceipts.Callback)
	mux.Handle("POST /api/v1/internal/image-quality/jobs/claim", ctx.guards.requireWorkerExecute(ctx.modules.Capture.ImageQualityHandler.ClaimJobs))
	mux.Handle("POST /api/v1/internal/image-quality/runs/{runId}/normalized-assets", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("image_quality_run", "runId", ctx.modules.Capture.ImageQualityHandler.CreateNormalizedAssetSlot)))
	mux.Handle("POST /api/v1/internal/image-quality/runs/{runId}/result", ctx.guards.requireWorkerCompletion(ctx.guards.withWorkerTaskReceiptSource("image_quality_run", "runId", ctx.modules.Capture.ImageQualityHandler.SubmitResult)))
	mux.Handle("POST /api/v1/internal/worker/files/{fileId}/download-ticket", ctx.guards.requireWorkerDownloadTicket("fileId", ctx.modules.Exam.FileHandler.IssueWorkerDownloadTicket))
	mux.Handle("POST /api/v1/internal/worker/files/upload-intent", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskScope(ctx.modules.Capture.ImageQualityHandler.PrepareNormalizedUpload)))
	mux.Handle("POST /api/v1/internal/worker/files/{fileId}/commit", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskScope(ctx.modules.Capture.ImageQualityHandler.CommitNormalizedUpload)))
	mux.Handle("POST /api/v1/internal/worker/tasks", ctx.guards.requireWorkerExecute(ctx.modules.Capture.WorkerRuntimeHandler.CreateTask))
	mux.Handle("POST /api/v1/internal/worker/tasks/claim", ctx.guards.requireWorkerExecute(ctx.modules.Capture.WorkerRuntimeHandler.Claim))
	mux.Handle("GET /api/v1/internal/worker/tasks/{taskId}", ctx.guards.requireWorkerRead(ctx.guards.withWorkerTaskScope(ctx.modules.Capture.WorkerRuntimeHandler.Get)))
	mux.Handle("POST /api/v1/internal/worker/tasks/{taskId}/heartbeat", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskScope(ctx.modules.Capture.WorkerRuntimeHandler.Heartbeat)))
	// 识别请求携带学生原图，复用活跃租约验证并避开持久化响应的通用幂等层。
	mux.Handle("POST /api/v1/internal/worker/tasks/{taskId}/ocr-vision", ctx.guards.requireWorkerCallback(ctx.guards.withWorkerTaskScope(ctx.modules.Capture.WorkerOCRVision.serve)))
	mux.Handle("POST /api/v1/internal/worker/tasks/{taskId}/complete", ctx.guards.requireWorkerCompletion(ctx.guards.withWorkerTaskCompletionScope(ctx.modules.Capture.WorkerRuntimeHandler.Complete)))
	// 旧 /fail 路由在现有 worker 升级前保留，走与 /failure 相同的权限和任务边界。
	mux.Handle("POST /api/v1/internal/worker/tasks/{taskId}/failure", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskScope(ctx.modules.Capture.WorkerRuntimeHandler.Fail)))
	mux.Handle("POST /api/v1/internal/worker/tasks/{taskId}/fail", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskScope(ctx.modules.Capture.WorkerRuntimeHandler.Fail)))
	mux.Handle("POST /api/v1/internal/worker/tasks/{taskId}/cancel", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskScope(ctx.modules.Capture.WorkerRuntimeHandler.Cancel)))
	mux.Handle("POST /api/v1/internal/worker/tasks/{taskId}/requeue", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskScope(ctx.modules.Capture.WorkerRuntimeHandler.Requeue)))
	mux.Handle("POST /api/v1/internal/paper-imports/{id}/decode-result", ctx.guards.requireWorkerCompletion(ctx.guards.withWorkerTaskReceiptSource("paper_import_job", "id", ctx.modules.Exam.PaperHandler.CompletePaperImportDecode)))
	mux.Handle("POST /api/v1/internal/paper-imports/{id}/ocr-result", ctx.guards.requireWorkerCompletion(ctx.guards.withWorkerTaskReceiptSource("paper_import_job", "id", ctx.modules.Exam.PaperHandler.CompletePaperImportOCR)))
	mux.Handle("POST /api/v1/internal/paper-imports/{id}/formula-result", ctx.guards.requireWorkerCompletion(ctx.guards.withWorkerTaskReceiptSource("paper_import_job", "id", ctx.modules.Exam.PaperHandler.CompletePaperImportFormula)))
	mux.Handle("POST /api/v1/internal/paper-imports/{id}/failure", ctx.guards.requireWorkerCallback(ctx.guards.withWorkerTaskSource("paper_import_job", "id", ctx.modules.Exam.PaperHandler.FailPaperImportRuntime)))
	mux.Handle("POST /api/v1/internal/capture/files/{fileId}/upload-intents", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("capture_file", "fileId", ctx.modules.Capture.CaptureHandler.PrepareDecodeUpload)))
	mux.Handle("POST /api/v1/internal/capture/files/{fileId}/upload-intents/{intentId}/commit", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("capture_file", "fileId", ctx.modules.Capture.CaptureHandler.CommitDecodeUpload)))
	mux.Handle("POST /api/v1/internal/capture/files/{fileId}/result", ctx.guards.requireWorkerCompletion(ctx.guards.withWorkerTaskReceiptSource("capture_file", "fileId", ctx.modules.Capture.CaptureHandler.CompleteFile)))
	mux.Handle("POST /api/v1/internal/capture/files/{fileId}/failure", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("capture_file", "fileId", ctx.modules.Capture.CaptureHandler.FailFile)))
	mux.Handle("POST /api/v1/internal/capture/files/{fileId}/fail", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("capture_file", "fileId", ctx.modules.Capture.CaptureHandler.FailFile)))
	mux.Handle("POST /api/v1/internal/page-registration-runs/{runId}/upload-intents", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("page_registration_run", "runId", ctx.modules.Capture.CaptureHandler.PrepareRegistrationUpload)))
	mux.Handle("POST /api/v1/internal/page-registration-runs/{runId}/upload-intents/{intentId}/commit", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("page_registration_run", "runId", ctx.modules.Capture.CaptureHandler.CommitRegistrationUpload)))
	mux.Handle("POST /api/v1/internal/page-registration-runs/{runId}/result", ctx.guards.requireWorkerCompletion(ctx.guards.withWorkerTaskReceiptSource("page_registration_run", "runId", ctx.modules.Capture.CaptureHandler.CompleteRegistration)))
	mux.Handle("POST /api/v1/internal/page-registration-runs/{runId}/failure", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("page_registration_run", "runId", ctx.modules.Capture.CaptureHandler.FailRegistration)))
	mux.Handle("POST /api/v1/internal/page-registration-runs/{runId}/fail", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("page_registration_run", "runId", ctx.modules.Capture.CaptureHandler.FailRegistration)))
	mux.Handle("POST /api/v1/internal/page-template-match-runs/{runId}/result", ctx.guards.requireWorkerCompletion(ctx.guards.withWorkerTaskReceiptSource("page_template_match_run", "runId", ctx.modules.Capture.CaptureHandler.CompleteTemplateMatch)))
	mux.Handle("POST /api/v1/internal/page-template-match-runs/{runId}/failure", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("page_template_match_run", "runId", ctx.modules.Capture.CaptureHandler.FailTemplateMatch)))
	mux.Handle("POST /api/v1/internal/page-template-match-runs/{runId}/fail", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("page_template_match_run", "runId", ctx.modules.Capture.CaptureHandler.FailTemplateMatch)))
	mux.Handle("POST /api/v1/internal/page-registration-corrections/{id}/result", ctx.guards.requireWorkerCompletion(ctx.guards.withWorkerTaskReceiptSource("page_registration_correction", "id", ctx.modules.Capture.CaptureHandler.CompleteRegistrationCorrection)))
	mux.Handle("POST /api/v1/internal/page-registration-corrections/{id}/failure", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("page_registration_correction", "id", ctx.modules.Capture.CaptureHandler.FailRegistrationCorrection)))
	mux.Handle("GET /api/v1/internal/answer-segments/{id}/image", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskPayload("id", "answer_segment_id", ctx.modules.Exam.SegmentHandler.GetImage)))
	mux.Handle("POST /api/v1/internal/omr-runs/{runId}/result", ctx.guards.requireWorkerCompletion(ctx.guards.withWorkerTaskReceiptSource("omr_run", "runId", ctx.modules.Grading.GradingHandler.CompleteOMR)))
	mux.Handle("POST /api/v1/internal/omr-runs/{runId}/failure", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("omr_run", "runId", ctx.modules.Grading.GradingHandler.FailOMR)))
	// Go Worker 直接执行评分，兼容回调只处理已有租约的状态和完成回执。
	mux.Handle("POST /api/v1/internal/subjective-grading/runs/{runId}/result", ctx.guards.requireWorkerCompletion(ctx.guards.withWorkerTaskReceiptSource("subjective_grading_run", "runId", ctx.modules.Grading.SubjectiveHandler.CompleteWorker)))
	mux.Handle("POST /api/v1/internal/subjective-grading/runs/{runId}/failure", ctx.guards.requireWorkerExecute(ctx.guards.withWorkerTaskSource("subjective_grading_run", "runId", ctx.modules.Grading.SubjectiveHandler.FailWorker)))
	mux.Handle("GET /api/v1/internal/worker/metrics", ctx.guards.requireWorkerRead(ctx.modules.Capture.WorkerRuntimeHandler.Metrics))
}

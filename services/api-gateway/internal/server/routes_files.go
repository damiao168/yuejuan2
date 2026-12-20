package server

import (
	"edugrade-enterprise/services/api-gateway/internal/auth"
	"net/http"
)

// 普通文件操作按 file:manage 授权；Worker 的上传和下载只使用活动任务的租户及文件边界。
func registerFileRoutes(mux *http.ServeMux, ctx routerContext) {
	mux.Handle("POST /api/v1/files", ctx.guards.requireTaskScopedFileUpload(ctx.modules.Exam.FileHandler.Upload))
	mux.Handle("GET /api/v1/files/{id}", ctx.guards.requireFileManage(ctx.modules.Exam.FileHandler.Get))
	mux.Handle("GET /api/v1/files/{id}/download", ctx.guards.requireTaskScopedFileManage("id", ctx.modules.Exam.FileHandler.Download))
	mux.Handle("DELETE /api/v1/files/{id}", ctx.guards.requireFileManage(ctx.modules.Exam.FileHandler.Delete))
	// 全局巡检状态包含跨租户存储位置，只有保留平台租户的管理员可以调用维护读取器。
	mux.Handle("GET /api/v1/system/file-reconciliation", ctx.guards.requireAuth(auth.RequirePlatformAdmin(http.HandlerFunc(ctx.modules.Exam.FileHandler.ReconciliationStatus))))
}

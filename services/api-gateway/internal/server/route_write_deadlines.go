package server

import (
	"errors"
	"net/http"
	"path"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

const (
	legacyWriteBudget    = 780 * time.Second
	aiResponseWriteGrace = 30 * time.Second
	maxWriteDuration     = time.Duration(1<<63 - 1)
)

func routeWriteBudgets(aiOperationBudget time.Duration) map[string]time.Duration {
	if aiOperationBudget <= 0 {
		aiOperationBudget = legacyWriteBudget - aiResponseWriteGrace
	}
	aiWriteBudget := min(aiOperationBudget, maxWriteDuration-aiResponseWriteGrace) + aiResponseWriteGrace
	return map[string]time.Duration{
		// 权限和材料检查可能在 SSE 首帧前用完业务预算。首帧发出后由 SSEWriter 按写入刷新期限。
		"POST /api/v1/school-assistant/conversations/stream": 210 * time.Second,
		"POST /api/v1/ai-chat/completions/stream":            legacyWriteBudget,
		"POST /api/v1/ai-chat/completions":                   legacyWriteBudget,

		// 同步 AI 路由使用受治理的模型超时，给失败响应留出写回时间。
		"POST /api/v1/answer-segments/{id}/subjective-ai-grade":             aiWriteBudget,
		"POST /api/v1/paper-imports/{id}/rubric-draft":                      aiWriteBudget,
		"POST /api/v1/exams/{examId}/questions/{questionId}/rubric-draft":   aiWriteBudget,
		"POST /api/v1/exams/{examId}/grading-ai-plan/probe":                 aiWriteBudget,
		"POST /api/v1/platform/grading-model-selection/probe":               aiWriteBudget,
		"POST /api/v1/exams/{examId}/answer-sheet-page-order":               270 * time.Second,
		"POST /api/v1/capture/uploads/{id}/complete":                        180 * time.Second,
		"POST /api/v1/answer-sheet-templates/{id}/analyze-page":             120 * time.Second,
		"POST /api/v1/exams/{examId}/answer-sheet-template-library/resolve": 120 * time.Second,
		workerOCRVisionRoute: 120 * time.Second,
		"POST /api/v1/platform/model-api-configs/{id}/probe": 120 * time.Second,
		"PATCH /api/v1/platform/model-api-configs/{id}":      120 * time.Second,

		// 旧同步接口仍可能生成整份产物。下载即使持续传输也可能超过 60 秒，需要独立的总写入上限。
		"POST /api/v1/files":                                                           legacyWriteBudget,
		"GET /api/v1/files/{id}/download":                                              legacyWriteBudget,
		"GET /api/v1/answer-sheet-print-batches/{id}/package.pdf":                      legacyWriteBudget,
		"GET /api/v1/answer-sheet-templates/{id}/print-source":                         legacyWriteBudget,
		"POST /api/v1/answer-sheet-templates/{id}/student-barcodes":                    legacyWriteBudget,
		"POST /api/v1/audit-logs/export":                                               legacyWriteBudget,
		"POST /api/v1/exams/{examId}/reports/export":                                   legacyWriteBudget,
		"GET /api/v1/exams/{examId}/grades/export":                                     legacyWriteBudget,
		"GET /api/v1/exams/{examId}/grades/export/report":                              legacyWriteBudget,
		"GET /api/v1/exams/{examId}/score-releases/export":                             legacyWriteBudget,
		"GET /api/v1/audit-log-exports/{exportId}/download":                            legacyWriteBudget,
		"GET /api/v1/exams/{examId}/score-release-exports/{exportId}/download":         legacyWriteBudget,
		"GET /api/v1/exams/{examId}/report-exports/{exportId}/download":                legacyWriteBudget,
		"GET /api/v1/answer-sheet-print-batches/{id}/package-jobs/{exportId}/download": legacyWriteBudget,
	}
}

func withRouteWriteBudgets(mux *http.ServeMux, defaultBudget time.Duration, budgets map[string]time.Duration) http.Handler {
	if defaultBudget <= 0 {
		return mux
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/") {
			// 复用参数门禁已经匹配的模式；直接调用本中间件时仍由同一 mux 匹配。
			pattern := r.Pattern
			if pattern == "" {
				_, pattern = mux.Handler(r)
			}
			budget := budgets[pattern]
			escapedPath := r.URL.EscapedPath()
			if budget > defaultBudget && path.Clean(escapedPath) == escapedPath {
				// 清理路径的重定向沿用监听器默认期限。真实监听器支持更改期限，内存测试写入器可不支持。
				err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(budget))
				if err != nil && !errors.Is(err, http.ErrNotSupported) {
					httpx.Error(w, r, http.StatusServiceUnavailable, "write_deadline_unavailable", "无法为此请求设置响应期限，请稍后重试。")
					return
				}
			}
		}
		mux.ServeHTTP(w, r)
	})
}

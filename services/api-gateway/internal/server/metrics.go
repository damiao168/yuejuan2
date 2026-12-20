package server

import (
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/observability"
)

// NewMetricsHandler 只导出指标，不挂载账户、业务或健康路由。
// registry 必须与业务采集链共用；抓取本身不经过业务指标中间件。
func NewMetricsHandler(registry *observability.Registry) http.Handler {
	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", registry)
	return metricsMux
}

package observability

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/modelprovider"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// 桶边界单位为秒，供 HTTP 与数据库延迟共用，保持已有告警查询的边界不变。
var durationBuckets = [...]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

var aiGradingMetricVersions = [...]string{"v1", "v2", "v3"}

// Registry 持有单个网关实例的指标，业务采集与内部监听共用此实例。
// 采集器注册到独立注册表，多个网关实例或测试可以在同一进程内运行。
type Registry struct {
	handler            http.Handler
	requests           *publishedVec[prometheus.Counter]
	errors             *publishedVec[prometheus.Counter]
	outcomes           *publishedVec[prometheus.Counter]
	durations          *publishedVec[prometheus.Observer]
	dbQueries          *publishedVec[prometheus.Observer]
	dbSlow             *publishedVec[prometheus.Counter]
	dbRLSSwitches      prometheus.Counter
	authSessionGrants  *publishedVec[prometheus.Counter]
	modelProbes        *publishedVec[prometheus.Counter]
	aiGradingRequests  *publishedVec[prometheus.Counter]
	legacyMatching     *publishedVec[prometheus.Counter]
	goroutinePanics    *publishedVec[prometheus.Counter]
	binaryStreamErrors *publishedVec[prometheus.Counter]
	inFlight           prometheus.Gauge
	providers          providerMetrics
	workerQueues       workerQueueMetrics
}

func NewRegistry() *Registry {
	r := &Registry{
		requests: newCounterVec(prometheus.CounterOpts{
			Name: "edugrade_http_requests_total", Help: "Total HTTP requests.",
		}, []string{"method", "route", "status"}),
		errors: newCounterVec(prometheus.CounterOpts{
			Name: "edugrade_http_errors_total", Help: "HTTP errors grouped by stable application error code.",
		}, []string{"method", "route", "error_code"}),
		outcomes: newCounterVec(prometheus.CounterOpts{
			Name: "edugrade_operation_outcomes_total", Help: "Operation recovery outcomes grouped by stable result status.",
		}, []string{"method", "route", "outcome"}),
		durations: newHistogramVec(prometheus.HistogramOpts{
			Name: "edugrade_http_request_duration_seconds", Help: "HTTP request duration.", Buckets: durationBuckets[:],
		}, []string{"method", "route"}),
		dbQueries: newHistogramVec(prometheus.HistogramOpts{
			Name: "edugrade_postgres_query_duration_seconds", Help: "PostgreSQL query duration without SQL text or parameters.", Buckets: durationBuckets[:],
		}, []string{"operation", "outcome"}),
		dbSlow: newCounterVec(prometheus.CounterOpts{
			Name: "edugrade_postgres_slow_queries_total", Help: "PostgreSQL queries exceeding the configured threshold.",
		}, []string{"operation"}),
		dbRLSSwitches: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "edugrade_db_rls_context_switches_total", Help: "PostgreSQL tenant scope binding attempts.",
		}),
		authSessionGrants: newCounterVec(prometheus.CounterOpts{
			Name: "edugrade_auth_session_grant_cache_total", Help: "Session grant cache attempts by outcome.",
		}, []string{"outcome"}),
		modelProbes: newCounterVec(prometheus.CounterOpts{
			Name: "edugrade_managed_model_probes_total", Help: "Managed model checks by bounded provider and error category.",
		}, []string{"operation", "provider", "error_code", "failure_stage"}),
		aiGradingRequests: newCounterVec(prometheus.CounterOpts{
			Name: "edugrade_ai_grading_requests_total", Help: "Logical remote grading calls by contract version and final outcome.",
		}, []string{"ai_contract_version", "outcome"}),
		legacyMatching: newLegacyMatchingCounter(),
		goroutinePanics: newCounterVec(prometheus.CounterOpts{
			Name: "edugrade_goroutine_panics_total", Help: "Recovered panics by background execution boundary.",
		}, []string{"worker"}),
		binaryStreamErrors: newCounterVec(prometheus.CounterOpts{
			Name: "edugrade_binary_stream_errors_total", Help: "Incomplete binary responses excluding client disconnects.",
		}, []string{"resource_type"}),
		inFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "edugrade_http_requests_in_flight", Help: "Current in-flight HTTP requests.",
		}),
	}
	// 每个评分版本的成功和失败在零流量时也要可查，便于观察协议退役。
	for _, version := range aiGradingMetricVersions {
		r.aiGradingRequests.WithLabelValues(version, "success")
		r.aiGradingRequests.WithLabelValues(version, "error")
	}
	registry := prometheus.NewRegistry()
	registry.MustRegister(
		r.requests, r.errors, r.outcomes, r.durations, r.dbQueries, r.dbSlow, r.dbRLSSwitches, r.authSessionGrants,
		r.modelProbes, r.aiGradingRequests, r.legacyMatching, r.goroutinePanics, r.binaryStreamErrors, r.inFlight, &r.providers, &r.workerQueues,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	r.handler = promhttp.HandlerFor(registry, promhttp.HandlerOpts{})
	return r
}

// ObserveAuthSessionGrantCache 只接受固定结果，避免会话、角色和租户标识进入指标。
func (r *Registry) ObserveAuthSessionGrantCache(outcome string) {
	if r == nil {
		return
	}
	switch outcome {
	case "hit", "miss", "stale", "invalid", "read_error", "write_error":
		r.authSessionGrants.WithLabelValues(outcome).Inc()
	}
}

// ObserveAIGradingRequest 在 HTTP 尝试后统计一次逻辑上的远程评分调用，包括最终的契约校验失败。
// 版本使用固定协议标签，请求、租户和模型标识绝不作为标签。
func (r *Registry) ObserveAIGradingRequest(version string, success bool) {
	if r == nil || !slices.Contains(aiGradingMetricVersions[:], version) {
		return
	}
	outcome := "error"
	if success {
		outcome = "success"
	}
	r.aiGradingRequests.WithLabelValues(version, outcome).Inc()
}

// ObserveManagedModelProbe 只记录取值受限的标签。
// 用户定义的供应商名称、地址、凭据和上游响应体绝不作为标签。
func (r *Registry) ObserveManagedModelProbe(operation, provider, errorCode, failureStage string, ok bool) {
	if r == nil {
		return
	}
	r.modelProbes.WithLabelValues(
		managedModelProbeOperation(operation),
		managedModelProbeProvider(provider),
		managedModelProbeErrorCode(errorCode, ok),
		managedModelProbeFailureStage(failureStage),
	).Inc()
}

func managedModelProbeOperation(value string) string {
	switch value {
	case "create", "validate", "models", "auto_create", "update", "quick", "capability":
		return value
	default:
		return "other"
	}
}

func managedModelProbeProvider(value string) string {
	switch value {
	case "deepseek", "aliyun", "openai", "zhipu", "moonshot", "anthropic", "gemini", "custom":
		return value
	default:
		return "other"
	}
}

func managedModelProbeErrorCode(value string, ok bool) string {
	if ok {
		return "none"
	}
	switch value {
	case "provider_timeout", "provider_unavailable", "provider_rate_limited", "provider_error", modelprovider.CircuitOpenCode,
		"provider_invalid_response", "credential_invalid", "model_permission_denied", "model_not_found",
		"invalid_endpoint", "invalid_json", "no_choices", "response_format_unsupported",
		"quick_probe_unsupported":
		return value
	default:
		return "other"
	}
}

func managedModelProbeFailureStage(value string) string {
	switch value {
	case "dns", "connect", "tls", "ttfb", "response", "body", "request":
		return value
	default:
		return "none"
	}
}

// ObserveRLSContextSwitch 统计 RLS 租户绑定尝试，不带租户标签。
func (r *Registry) ObserveRLSContextSwitch() {
	r.dbRLSSwitches.Inc()
}

// ObserveDatabaseQuery 以已分类的 SQL 操作为标签，此处再次限值以防调用方传入原始 SQL。
func (r *Registry) ObserveDatabaseQuery(operation string, outcome string, duration time.Duration, slow bool) {
	operation = strings.ToLower(strings.TrimSpace(operation))
	switch operation {
	case "":
		operation = "unknown"
	case "select", "insert", "update", "delete", "with", "copy", "begin", "commit", "rollback", "unknown":
	default:
		operation = "other"
	}
	if outcome != "error" {
		outcome = "ok"
	}
	r.dbQueries.WithLabelValues(operation, outcome).Observe(duration.Seconds())
	if slow {
		r.dbSlow.WithLabelValues(operation).Inc()
	}
}

// ObserveRequest 的 route 参数须为注册路由模板。匹配前结束的请求传空字符串。
func (r *Registry) ObserveRequest(method string, route string, status int, duration time.Duration) {
	r.observeRequest(method, route, status, duration, "", "")
}

func (r *Registry) observeRequest(method string, route string, status int, duration time.Duration, errorCode string, outcome string) {
	// 方法由客户端提供；未知方法收敛为固定标签，不能让任意输入永久增加指标序列。
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace:
	default:
		method = "other"
	}
	if route == "" {
		route = "unmatched"
	}
	r.requests.WithLabelValues(method, route, strconv.Itoa(status)).Inc()
	if errorCode != "" {
		r.errors.WithLabelValues(method, route, metricHTTPErrorCode(errorCode)).Inc()
	}
	if outcome != "" {
		r.outcomes.WithLabelValues(method, route, metricOperationOutcome(outcome)).Inc()
	}
	r.durations.WithLabelValues(method, route).Observe(duration.Seconds())
}

// 响应头可包含调用方的动态诊断值。仅允许值班查询和通用网关错误使用独立序列。
// 试卷导入和租约错误供 docs/deployment/reliability-000123-runbook.md 中的查询使用。
func metricHTTPErrorCode(value string) string {
	switch value {
	case "auth_rate_limiter_unavailable", "auth_service_unavailable", "configuration_conflict",
		"cors_origin_forbidden", "csrf_validation_failed", "forbidden", "internal_error",
		"invalid_pagination", "invalid_request", "unauthenticated",
		"paper_import_failure_commit_failed", "paper_import_lease_expired", "paper_import_lease_mismatch",
		"paper_import_list_failed", "paper_import_result_commit_failed", "paper_import_unavailable",
		"paper_import_version_or_result_conflict", "worker_task_lease_expired", "worker_task_lease_mismatch":
		return value
	default:
		return "other"
	}
}

func metricOperationOutcome(value string) string {
	switch value {
	case "not_accepted", "processing", "rejected", "succeeded", "takeover_ready", "unknown":
		return value
	default:
		return "other"
	}
}

func (r *Registry) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			started := time.Now()
			r.inFlight.Inc()
			defer r.inFlight.Dec()
			recorder := &responseRecorder{ResponseWriter: w, status: http.StatusOK}
			req = req.WithContext(context.WithValue(req.Context(), registryContextKey{}, r))
			next.ServeHTTP(recorder, req)
			// CORS/CSRF 等可能在匹配路由前结束请求；空 Pattern 统一为 unmatched，不能采集原始资源路径。
			r.observeRequest(req.Method, req.Pattern, recorder.status, time.Since(started),
				recorder.Header().Get(httpx.ErrorCodeHeader), recorder.Header().Get(httpx.OperationOutcomeHeader))
		})
	}
}

// ReportRequestPanic 使用请求所属网关的注册表，未经过指标中间件的调用仍记录脱敏堆栈。
func ReportRequestPanic(ctx context.Context, worker, stack string) {
	registry, _ := ctx.Value(registryContextKey{}).(*Registry)
	registry.ObserveGoroutinePanic(worker)
	slog.ErrorContext(ctx, "background execution panicked", "event", "goroutine_panic", "worker", worker, "stack", stack)
}

// ObserveGoroutinePanic 只接受代码中固定的后台执行标签。
func (r *Registry) ObserveGoroutinePanic(worker string) {
	if r == nil {
		return
	}
	switch worker {
	case "subjective_panel", "subjective_image_panel", "capture_upload_stream", "idempotency_cleanup",
		"file_reconciliation", "outbox_dispatch", "processing_projection", "paper_parse", "rubric_draft",
		"scoring_coordinator", "worker_exhaustion_recovery", "wechat_challenge_cleanup", "worker_queue_metrics",
		"private_export", "print_package", "private_export_expiration", "export_heartbeat", "export_render",
		"school_public_page_fetch", "school_public_page_read", "sse_heartbeat", "worker_metrics_serve", "gateway_worker_watch",
		"gateway_api_serve", "gateway_internal_tls_serve", "gateway_metrics_serve", "readiness_probe",
		"gateway_api_shutdown", "gateway_internal_tls_shutdown", "gateway_metrics_shutdown":
	default:
		worker = "other"
	}
	r.goroutinePanics.WithLabelValues(worker).Inc()
}

func (r *Registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.handler.ServeHTTP(w, req)
}

type responseRecorder struct {
	http.ResponseWriter
	status int
}

func (r *responseRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *responseRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

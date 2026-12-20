package deps

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/minioadapter"
	"edugrade-enterprise/services/api-gateway/internal/safego"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/minio/minio-go/v7"
	"github.com/redis/go-redis/v9"
)

// Checker 的 Check 应响应上下文取消，网络客户端还要设置自身的超时。
// 名称、状态和说明由汇总方直接读取，不能执行阻塞操作。
type Checker interface {
	Name() string
	Check(ctx context.Context) error
}

type CheckResult struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Required   bool   `json:"required"`
	Error      string `json:"error,omitempty"`
	Detail     string `json:"detail,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	CheckedAt  string `json:"checked_at"`
}

var ErrNotConfigured = errors.New("dependency not configured")

type PostgresChecker struct {
	db *sql.DB
}

func NewPostgresChecker(db *sql.DB) *PostgresChecker {
	return &PostgresChecker{db: db}
}

func (c *PostgresChecker) Name() string {
	return "postgres"
}

func (c *PostgresChecker) Check(ctx context.Context) error {
	return c.db.PingContext(ctx)
}

type RedisChecker struct {
	client *redis.Client
}

type AuthRateLimiterChecker struct {
	degraded func() bool
	probe    func(context.Context) error
}

func NewAuthRateLimiterChecker(degraded func() bool) AuthRateLimiterChecker {
	return AuthRateLimiterChecker{degraded: degraded}
}

func (c AuthRateLimiterChecker) Name() string { return "auth_rate_limiter" }

func (c AuthRateLimiterChecker) WithProbe(probe func(context.Context) error) AuthRateLimiterChecker {
	c.probe = probe
	return c
}

func (c AuthRateLimiterChecker) Check(ctx context.Context) error {
	if c.probe != nil {
		if err := c.probe(ctx); err != nil {
			return err
		}
	}
	if c.degraded != nil && c.degraded() {
		return errors.New("distributed authentication rate limiter is degraded")
	}
	return nil
}

func NewRedisChecker(cfg config.RedisConfig) (*RedisChecker, func() error, error) {
	options, err := redisOptions(cfg)
	if err != nil {
		return nil, nil, err
	}
	client := redis.NewClient(options)
	return &RedisChecker{client: client}, client.Close, nil
}

// NewRedisRequestLimiterClient 复用 Redis 认证与 TLS 配置，独立限制预占请求的等待时间。
// 请求结果不明时直接交回调用方，禁止客户端重试可能已经执行的写操作。
func NewRedisRequestLimiterClient(cfg config.RedisConfig) (*redis.Client, error) {
	return newBoundedRedisClient(cfg, 500*time.Millisecond, 10)
}

// NewRedisSessionGrantCacheClient 为缓存使用独立的小连接池。Redis 拥塞不能占住登录限流的连接。
func NewRedisSessionGrantCacheClient(cfg config.RedisConfig) (*redis.Client, error) {
	return newBoundedRedisClient(cfg, 25*time.Millisecond, 4)
}

func newBoundedRedisClient(cfg config.RedisConfig, timeout time.Duration, capacity int) (*redis.Client, error) {
	options, err := redisOptions(cfg)
	if err != nil {
		return nil, err
	}
	options.MaxRetries = -1
	options.ContextTimeoutEnabled = true
	options.DialTimeout = timeout
	options.ReadTimeout = timeout
	options.WriteTimeout = timeout
	options.PoolTimeout = timeout
	options.PoolSize = capacity
	options.MaxActiveConns = capacity
	return redis.NewClient(options), nil
}

func redisOptions(cfg config.RedisConfig) (*redis.Options, error) {
	options := &redis.Options{
		Addr:     cfg.Addr,
		Username: cfg.Username,
		Password: cfg.Password,
		DB:       cfg.DB,
	}
	if cfg.TLSEnabled {
		tlsConfig, err := newRedisTLSConfig(cfg)
		if err != nil {
			return nil, err
		}
		options.TLSConfig = tlsConfig
	}
	return options, nil
}

func newRedisTLSConfig(cfg config.RedisConfig) (*tls.Config, error) {
	tlsConfig := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: strings.TrimSpace(cfg.TLSServerName),
	}
	caFile := strings.TrimSpace(cfg.TLSCAFile)
	if caFile == "" {
		return tlsConfig, nil
	}

	caPEM, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("read Redis TLS CA file: %w", err)
	}
	rootCAs, err := x509.SystemCertPool()
	if err != nil || rootCAs == nil {
		rootCAs = x509.NewCertPool()
	}
	if ok := rootCAs.AppendCertsFromPEM(caPEM); !ok {
		return nil, fmt.Errorf("failed to load Redis TLS CA file %q: file contains no valid certificates", caFile)
	}
	tlsConfig.RootCAs = rootCAs
	return tlsConfig, nil
}

func (c *RedisChecker) Name() string {
	return "redis"
}

func (c *RedisChecker) Check(ctx context.Context) error {
	return c.client.Ping(ctx).Err()
}

func (c *RedisChecker) Client() redis.UniversalClient {
	return c.client
}

type MinIOChecker struct {
	client *minio.Client
	bucket string
}

func NewMinIOChecker(cfg config.MinIOConfig, bucket string) (*MinIOChecker, error) {
	client, err := minioadapter.NewClient(cfg)
	if err != nil {
		return nil, err
	}
	return &MinIOChecker{client: client, bucket: strings.TrimSpace(bucket)}, nil
}

func (c *MinIOChecker) Name() string {
	return "minio"
}

func (c *MinIOChecker) Check(ctx context.Context) error {
	if c.bucket == "" {
		return errors.New("MinIO bucket is not configured")
	}
	exists, err := c.client.BucketExists(ctx, c.bucket)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("MinIO bucket %q is missing; restore it before accepting traffic", c.bucket)
	}
	return nil
}

const httpProbeTimeout = 5 * time.Second
const maxAIServiceReadinessBytes = 4096

// HTTP 探针共用独立连接池。TLS 沿用系统信任库，Compose 通过 SSL_CERT_FILE 注入内部 CA。
var httpProbeClient = &http.Client{
	Transport: http.DefaultTransport.(*http.Transport).Clone(),
	Timeout:   httpProbeTimeout,
	// 健康状态由配置的服务直接回答，重定向不得把探针头转交其他地址。
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
}

type HTTPChecker struct {
	checkerName string
	url         string
	headers     map[string]string
	detail      string
	required    bool
	service     string
}

func NewQdrantChecker(cfg config.QdrantConfig) Checker {
	url := strings.TrimSpace(cfg.URL)
	if url == "" {
		return NotConfiguredChecker{CheckerName: "qdrant", DetailText: "EDUGRADE_QDRANT_URL 未配置/待接入"}
	}
	headers := map[string]string{}
	if cfg.APIKey != "" {
		headers["api-key"] = cfg.APIKey
	}
	return HTTPChecker{
		checkerName: "qdrant",
		url:         strings.TrimRight(url, "/") + "/healthz",
		headers:     headers,
		detail:      "Qdrant /healthz",
	}
}

func NewAIServiceChecker(cfg config.AIServiceConfig, environments ...string) Checker {
	environment := ""
	if len(environments) > 0 {
		environment = strings.ToLower(strings.TrimSpace(environments[0]))
	}
	url := strings.TrimSpace(cfg.URL)
	if url == "" && (environment == "" || environment == "development" || environment == "dev" || environment == "test" || environment == "local") {
		return StatusChecker{CheckerName: "ai_service", StatusValue: "mock", DetailText: "开发/测试 Mock，仅用于流程验证，不可作为正式评分结论"}
	}
	if url == "" && environment == "demo" && cfg.Enabled && cfg.AllowMock {
		return StatusChecker{CheckerName: "ai_service", StatusValue: "mock", DetailText: "Demo Mock 已显式启用，仅用于演示，不可作为正式评分结论"}
	}
	if !cfg.Enabled && (environment == "production" || environment == "staging" || environment == "demo") {
		return StatusChecker{CheckerName: "ai_service", StatusValue: "disabled", DetailText: "AI 阅卷已关闭；客观题规则评分和人工阅卷可继续使用"}
	}
	if url == "" {
		return NotConfiguredChecker{CheckerName: "ai_service", DetailText: "EDUGRADE_AI_SERVICE_URL 未配置/待接入"}
	}
	return HTTPChecker{
		checkerName: "ai_service",
		url:         strings.TrimRight(url, "/") + "/ready",
		detail:      "grading-agent model readiness /ready",
		// 合并入口和独立评分进程都使用此标识，文档进程的就绪结果不能代替评分状态。
		service: "grading-agent",
	}
}

// NewDocumentAIServiceChecker 核对显式配置的地址确实运行文档入口，防止误接只提供评分的进程。
func NewDocumentAIServiceChecker(baseURL string) Checker {
	return HTTPChecker{
		checkerName: "document_ai_service",
		url:         strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/ready",
		detail:      "document-ai-service readiness /ready",
		service:     "document-ai-service",
	}
}

func (c HTTPChecker) Name() string {
	return c.checkerName
}

func (c HTTPChecker) Detail() string {
	return c.detail
}

func (c HTTPChecker) RequiredForReadiness() bool {
	return c.required
}

func (c HTTPChecker) Check(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return err
	}
	for key, value := range c.headers {
		req.Header.Set(key, value)
	}
	resp, err := httpProbeClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("%s health endpoint returned %d", c.checkerName, resp.StatusCode)
	}
	if c.service != "" {
		var readiness struct {
			Service string `json:"service"`
			Status  string `json:"status"`
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxAIServiceReadinessBytes+1))
		if err != nil || len(body) > maxAIServiceReadinessBytes || json.Unmarshal(body, &readiness) != nil {
			return fmt.Errorf("%s health endpoint returned invalid readiness data", c.checkerName)
		}
		if readiness.Service != c.service {
			return fmt.Errorf("%s health endpoint did not identify %s", c.checkerName, c.service)
		}
		if readiness.Status != "ready" {
			return fmt.Errorf("%s health endpoint did not report ready", c.checkerName)
		}
	}
	return nil
}

type DetailedChecker interface {
	Detail() string
}

type StatusProvider interface {
	Status() string
}

// ReadinessProvider 标记可能不可用但不影响 API 进程留在负载均衡器中的可选能力；核心存储及协调检查器不实现它，仍为必需能力。
type ReadinessProvider interface {
	RequiredForReadiness() bool
}

func requiredForReadiness(checker Checker) bool {
	if provider, ok := checker.(ReadinessProvider); ok {
		return provider.RequiredForReadiness()
	}
	return true
}

// 探测之外还要调度协程、生成响应并写回客户端，为 /ready 的 5 秒上限预留 500 毫秒。
const readinessProbeBudget = 5*time.Second - 500*time.Millisecond

// ProbeSet 由同一网关的就绪和系统状态请求复用。每项依赖单独限制并发，
// 避免暂时忽略取消的客户端在反复探测时堆积，或占住其他依赖的名额。
type ProbeSet struct {
	checkers []Checker
	slots    []chan struct{}
	report   safego.Reporter
}

// NewProbeSet 为每项依赖留出少量并发名额，允许负载均衡探测和运维查询重叠。
func NewProbeSet(checkers []Checker, report safego.Reporter) *ProbeSet {
	s := &ProbeSet{checkers: checkers, slots: make([]chan struct{}, len(checkers)), report: report}
	for i := range s.slots {
		s.slots[i] = make(chan struct{}, 8)
	}
	return s
}

type probeOutcome struct {
	err      error
	finished time.Time
}

func (s *ProbeSet) start(ctx context.Context, i int) <-chan probeOutcome {
	// 每项只写一次。请求先返回时，迟到的结果不会卡住发送方，也不会改写已返回的切片。
	done := make(chan probeOutcome, 1)
	safego.Go(ctx, s.report, "readiness_probe", func(ctx context.Context) error {
		select {
		case s.slots[i] <- struct{}{}:
			defer func() { <-s.slots[i] }()
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return s.checkers[i].Check(ctx)
	}, func(err error) {
		if err == nil {
			err = ctx.Err()
		}
		done <- probeOutcome{err, time.Now()}
	})
	return done
}

func waitForProbe(ctx context.Context, done <-chan probeOutcome) probeOutcome {
	select {
	case outcome := <-done:
		return outcome
	case <-ctx.Done():
		// 按配置顺序汇总时，前一项可能刚耗尽预算。保留后面已经完成的结果。
		select {
		case outcome := <-done:
			return outcome
		default:
			return probeOutcome{ctx.Err(), time.Now()}
		}
	}
}

// CheckAll 执行单次探测。重复接收请求的服务应复用 ProbeSet，跨请求限制仍在执行的检查。
func CheckAll(ctx context.Context, timeout time.Duration, checkers []Checker) ([]CheckResult, bool) {
	return NewProbeSet(checkers, nil).CheckAll(ctx, timeout)
}

// CheckAll 并行检查依赖，整轮共用配置和请求中较短的时限，最长为 readinessProbeBudget。
// 可选依赖单独报告错误，返回布尔值只反映必需依赖是否都已就绪。
func (s *ProbeSet) CheckAll(ctx context.Context, timeout time.Duration) ([]CheckResult, bool) {
	ctx, cancel := context.WithTimeout(ctx, min(timeout, readinessProbeBudget))
	defer cancel()
	start := time.Now()
	pending := make([]<-chan probeOutcome, len(s.checkers))
	for i := range s.checkers {
		if ctx.Err() != nil {
			break
		}
		pending[i] = s.start(ctx, i)
	}
	results := make([]CheckResult, 0, len(s.checkers))
	allHealthy := true
	for i, checker := range s.checkers {
		outcome := waitForProbe(ctx, pending[i])
		err := outcome.err
		result := CheckResult{
			Name:       checker.Name(),
			Status:     "ok",
			Required:   requiredForReadiness(checker),
			DurationMS: outcome.finished.Sub(start).Milliseconds(),
			CheckedAt:  outcome.finished.UTC().Format(time.RFC3339),
		}
		if detailed, ok := checker.(DetailedChecker); ok {
			result.Detail = detailed.Detail()
		}
		if provider, ok := checker.(StatusProvider); ok {
			result.Status = provider.Status()
		}
		if err != nil {
			if errors.Is(err, ErrNotConfigured) {
				result.Status = "not_configured"
				if result.Detail == "" {
					result.Detail = "未配置/待接入"
				}
			} else {
				result.Status = "error"
				result.Error = err.Error()
			}
			if result.Required {
				allHealthy = false
			}
		}
		results = append(results, result)
	}
	return results, allHealthy
}

type StatusChecker struct {
	CheckerName string
	StatusValue string
	DetailText  string
	Required    bool
}

func (c StatusChecker) Name() string {
	return c.CheckerName
}

func (c StatusChecker) Status() string {
	return c.StatusValue
}

func (c StatusChecker) Detail() string {
	return c.DetailText
}

func (c StatusChecker) Check(context.Context) error {
	return nil
}

func (c StatusChecker) RequiredForReadiness() bool {
	return c.Required
}

type StaticChecker struct {
	CheckerName string
	Err         error
}

func (c StaticChecker) Name() string {
	return c.CheckerName
}

func (c StaticChecker) Check(context.Context) error {
	if c.Err != nil {
		return fmt.Errorf("%s: %w", c.CheckerName, c.Err)
	}
	return nil
}

type NotConfiguredChecker struct {
	CheckerName string
	DetailText  string
	Required    bool
}

func (c NotConfiguredChecker) Name() string {
	return c.CheckerName
}

func (c NotConfiguredChecker) Detail() string {
	if c.DetailText == "" {
		return "未配置/待接入"
	}
	return c.DetailText
}

func (c NotConfiguredChecker) Check(context.Context) error {
	return fmt.Errorf("%s: %w", c.CheckerName, ErrNotConfigured)
}

func (c NotConfiguredChecker) RequiredForReadiness() bool {
	return c.Required
}

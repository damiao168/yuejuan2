package server

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/deps"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"edugrade-enterprise/services/api-gateway/internal/modelquota"
	"edugrade-enterprise/services/api-gateway/internal/observability"
	"edugrade-enterprise/services/api-gateway/internal/platformschools"
	"edugrade-enterprise/services/api-gateway/internal/schoolassistant"
)

// Infrastructure 管理应用模块共享的进程级资源。
// 领域存储、服务和 handler 不放在这里。
type Infrastructure struct {
	Config                      config.Config
	Logger                      *logger.Logger
	DB                          *sql.DB
	MaintenanceDB               *sql.DB
	ObjectStore                 files.ReconciliationObjectStorage
	Checkers                    []deps.Checker
	Metrics                     *observability.Registry
	FileReconciler              *files.Reconciler
	LoginGuard                  auth.LoginAttemptGuard
	WechatLimiter               auth.WechatEntryLimiter
	SessionGrantCache           *auth.SessionGrantCache
	PublicSchoolLimiter         platformschools.PublicSchoolReadLimiter
	SchoolAssistantLimiter      schoolassistant.ConversationLimiter
	SchoolAssistantRequestQuota schoolassistant.ConversationRequestQuota
	ManagedChatLimiter          deps.ScopedRequestLimiter
	ManagedChatRequestQuota     modelquota.RequestLimiter
	cleanup                     []func() error
}

func newInfrastructure(ctx context.Context, cfg config.Config, logg *logger.Logger, gateway bool) (*Infrastructure, error) {
	infra := &Infrastructure{
		Config:   cfg,
		Logger:   logg,
		Checkers: make([]deps.Checker, 0, 5),
		Metrics:  observability.NewRegistry(),
		cleanup:  make([]func() error, 0, 5),
	}

	queryObserver := db.QueryObserver{
		SlowThreshold:           cfg.Observability.SlowRequestThreshold,
		Observe:                 infra.Metrics.ObserveDatabaseQuery,
		ObserveRLSContextSwitch: infra.Metrics.ObserveRLSContextSwitch,
		LogSlow: func(ctx context.Context, operation string, duration time.Duration, queryErr error) {
			logg.Warn(ctx, "slow database query observed", map[string]any{
				"event": "slow_database_query", "operation": operation,
				"duration_ms": duration.Milliseconds(), "failed": queryErr != nil,
			})
		},
	}
	openPostgres := db.OpenPostgres
	if !gateway {
		// 独立 Worker 不装业务路由，只需要允许维护操作的小型连接池。
		openPostgres = db.OpenMaintenancePostgres
	}
	postgresDB, closePostgres, err := openPostgres(cfg.Postgres, queryObserver)
	if err != nil {
		return nil, err
	}
	infra.DB = postgresDB
	infra.cleanup = append(infra.cleanup, closePostgres)
	// 先核对结构版本再装配存储和后台任务；失败时关闭连接，不启动会访问已删列的旧实例。
	schemaContext, cancelSchemaCheck := context.WithTimeout(ctx, 15*time.Second)
	err = db.VerifySchemaVersion(schemaContext, postgresDB)
	cancelSchemaCheck()
	if err != nil {
		infra.Close()
		return nil, err
	}
	if !gateway {
		infra.MaintenanceDB = postgresDB
	} else {
		// 即使关闭后台 Worker 和指标端口，平台巡检状态仍需通过独立维护池读取全局发现项。
		maintenanceDB, closeMaintenanceDB, err := db.OpenMaintenancePostgres(cfg.Postgres, queryObserver)
		if err != nil {
			infra.Close()
			return nil, err
		}
		infra.MaintenanceDB = maintenanceDB
		infra.cleanup = append(infra.cleanup, closeMaintenanceDB)
	}
	infra.Metrics.SetDatabaseStats(func() observability.DatabaseStats {
		stats := postgresDB.Stats()
		return observability.DatabaseStats{
			OpenConnections: stats.OpenConnections,
			InUse:           stats.InUse,
			Idle:            stats.Idle,
			WaitCount:       stats.WaitCount,
			WaitDuration:    stats.WaitDuration,
		}
	})
	infra.Checkers = append(infra.Checkers, deps.NewPostgresChecker(postgresDB))

	infra.ObjectStore, err = files.NewMinIOObjectStorage(cfg.MinIO)
	if err != nil {
		infra.Close()
		return nil, err
	}
	// 后台执行器只使用 PostgreSQL 和对象存储，不装配登录限流器或网关探针。
	if !gateway {
		infra.FileReconciler = files.NewReconciler(postgresDB, infra.ObjectStore)
		return infra, nil
	}

	redisChecker, closeRedis, err := deps.NewRedisChecker(cfg.Redis)
	if err != nil {
		infra.Close()
		return nil, err
	}
	infra.Checkers = append(infra.Checkers, redisChecker)
	infra.cleanup = append(infra.cleanup, closeRedis)
	infra.LoginGuard = auth.NewRedisLoginAttemptGuard(redisChecker.Client(), cfg.Auth.LoginFailureLimit, cfg.Auth.LoginFailureWindow)
	infra.WechatLimiter = auth.NewRedisWechatEntryLimiter(redisChecker.Client())
	if cfg.Auth.SessionGrantCacheEnabled {
		cacheClient, err := deps.NewRedisSessionGrantCacheClient(cfg.Redis)
		if err != nil {
			infra.Close()
			return nil, err
		}
		infra.cleanup = append(infra.cleanup, cacheClient.Close)
		infra.SessionGrantCache = auth.NewRedisSessionGrantCache(cacheClient, cfg.ModelSecrets.ReviewEvidenceKey, infra.Metrics.ObserveAuthSessionGrantCache)
	}
	schoolLimiterClient, err := deps.NewRedisRequestLimiterClient(cfg.Redis)
	if err != nil {
		infra.Close()
		return nil, err
	}
	infra.cleanup = append(infra.cleanup, schoolLimiterClient.Close)
	infra.PublicSchoolLimiter = platformschools.NewRedisPublicSchoolReadLimiter(schoolLimiterClient)
	// 公开查询的请求量不能占住登录后学校助手的限流连接。
	assistantLimiterClient, err := deps.NewRedisRequestLimiterClient(cfg.Redis)
	if err != nil {
		infra.Close()
		return nil, err
	}
	infra.cleanup = append(infra.cleanup, assistantLimiterClient.Close)
	infra.SchoolAssistantLimiter = schoolassistant.NewRedisConversationLimiter(assistantLimiterClient)
	if cfg.SchoolAssistant.RequestsPerMinute > 0 {
		infra.SchoolAssistantRequestQuota = modelquota.NewRedisLimiter(assistantLimiterClient)
	}
	managedChatLimiterClient, err := deps.NewRedisRequestLimiterClient(cfg.Redis)
	if err != nil {
		infra.Close()
		return nil, err
	}
	infra.cleanup = append(infra.cleanup, managedChatLimiterClient.Close)
	infra.ManagedChatLimiter = modelgovernance.NewRedisManagedChatLimiter(managedChatLimiterClient)
	if cfg.ManagedChatRequestsPerMinute > 0 {
		infra.ManagedChatRequestQuota = modelquota.NewManagedChatRedisLimiter(managedChatLimiterClient)
	}
	if status, ok := infra.LoginGuard.(auth.LoginLimiterStatus); ok {
		// 微信入口使用独立计数，但任一启用的认证限流器退化都应反映到同一个就绪和指标边界。
		degraded := func() bool {
			wechatStatus, _ := infra.WechatLimiter.(auth.LoginLimiterStatus)
			return status.Degraded() || cfg.Auth.WechatEnabled && wechatStatus != nil && wechatStatus.Degraded()
		}
		infra.Metrics.SetAuthRateLimiterDegraded(degraded)
		checker := deps.NewAuthRateLimiterChecker(degraded).WithProbe(func(ctx context.Context) error {
			var probeErr error
			if prober, ok := infra.LoginGuard.(auth.LoginLimiterProber); ok {
				probeErr = prober.Probe(ctx)
			}
			if prober, ok := infra.WechatLimiter.(auth.LoginLimiterProber); cfg.Auth.WechatEnabled && ok {
				probeErr = errors.Join(probeErr, prober.Probe(ctx))
			}
			return probeErr
		})
		infra.Checkers = append(infra.Checkers, checker)
	}

	minioChecker, err := deps.NewMinIOChecker(cfg.MinIO, cfg.Files.Bucket)
	if err != nil {
		infra.Close()
		return nil, err
	}
	infra.Checkers = append(infra.Checkers, minioChecker)
	infra.Checkers = append(infra.Checkers, deps.NewQdrantChecker(cfg.Qdrant))
	infra.Checkers = append(infra.Checkers, deps.NewAIServiceChecker(cfg.AIService, cfg.Service.Environment))
	if cfg.AIService.DocumentURL != "" {
		infra.Checkers = append(infra.Checkers, deps.NewDocumentAIServiceChecker(cfg.AIService.DocumentURL))
	}

	if cfg.Service.MetricsPort > 0 {
		infra.startQueueMetrics()
	}
	return infra, nil
}

// forMaintenance 让内嵌 Worker 复用领域装配但独立使用维护连接。原基础设施继续负责关闭资源。
func (i Infrastructure) forMaintenance() *Infrastructure {
	i.DB = i.MaintenanceDB
	i.FileReconciler = files.NewReconciler(i.DB, i.ObjectStore)
	i.SessionGrantCache = nil
	i.SchoolAssistantLimiter = nil
	i.SchoolAssistantRequestQuota = nil
	i.ManagedChatLimiter = nil
	i.ManagedChatRequestQuota = nil
	i.cleanup = nil
	return &i
}

// 记录固定任务标签与堆栈。发生 panic 后让循环退出，持久化任务由原有租约恢复。
func (i *Infrastructure) reportBackgroundPanic(ctx context.Context, name, stack string) {
	i.Metrics.ObserveGoroutinePanic(name)
	if i.Logger != nil {
		i.Logger.Error(ctx, "background execution panicked", map[string]any{
			"event": "goroutine_panic", "worker": name, "stack": stack,
		})
	}
}

func (i *Infrastructure) Close() {
	var failures int
	// 逆序先等后台采样退出，再释放 Redis 和数据库。单个清理失败也要继续后续清理。
	for index := len(i.cleanup) - 1; index >= 0; index-- {
		if err := i.cleanup[index](); err != nil {
			failures++
		}
	}
	if i.Logger == nil {
		return
	}
	if failures != 0 {
		i.Logger.Error(context.Background(), "infrastructure cleanup finished with errors", map[string]any{"failed_steps": failures})
		return
	}
	i.Logger.Info(context.Background(), "infrastructure cleanup finished", nil)
}

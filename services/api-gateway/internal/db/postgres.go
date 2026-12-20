package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

type QueryObserver struct {
	SlowThreshold           time.Duration
	Observe                 func(operation string, outcome string, duration time.Duration, slow bool)
	LogSlow                 func(ctx context.Context, operation string, duration time.Duration, queryErr error)
	ObserveRLSContextSwitch func()
}

type postgresPoolMode uint8

const (
	postgresBusiness postgresPoolMode = iota
	postgresMaintenance
	postgresTenantCommand
)

// OpenPostgres 创建连接池。启用租户隔离时，连接固定运行角色，事务固定 BeginTx 的租户。
// 返回的清理函数可重复调用，并负责释放 pgx 注册配置；创建连接池本身不验证连通性。
func OpenPostgres(cfg config.PostgresConfig, observers ...QueryObserver) (*sql.DB, func() error, error) {
	return openPostgres(cfg, postgresBusiness, observers...)
}

// OpenMaintenancePostgres 供进程级任务显式使用。小池限制维护任务对短事务连接的争用。
func OpenMaintenancePostgres(cfg config.PostgresConfig, observers ...QueryObserver) (*sql.DB, func() error, error) {
	if cfg.MaxOpenConns <= 0 || cfg.MaxOpenConns > 4 {
		cfg.MaxOpenConns = 4
	}
	return openPostgres(cfg, postgresMaintenance, observers...)
}

// OpenTenantCommandPostgres 供单校命令使用。沿用受限运行身份及 DSN 或数据库指定的超时，
// 调用方仍须绑定已选租户和命令总时限，不能进入跨租户维护作用域。
func OpenTenantCommandPostgres(dsn string) (*sql.DB, func() error, error) {
	return openPostgres(config.PostgresConfig{
		DSN: dsn, TenantRLSEnabled: true, MaxOpenConns: 1, MaxIdleConns: 1,
	}, postgresTenantCommand)
}

func openPostgres(cfg config.PostgresConfig, mode postgresPoolMode, observers ...QueryObserver) (*sql.DB, func() error, error) {
	connConfig, err := newPostgresConnConfig(cfg, mode, observers...)
	if err != nil {
		return nil, nil, err
	}
	registeredConfig := stdlib.RegisterConnConfig(connConfig)
	var database *sql.DB
	if cfg.TenantRLSEnabled {
		driverContext, ok := stdlib.GetDefaultDriver().(driver.DriverContext)
		if !ok {
			stdlib.UnregisterConnConfig(registeredConfig)
			return nil, nil, fmt.Errorf("pgx driver does not support connectors")
		}
		connector, connectorErr := driverContext.OpenConnector(registeredConfig)
		if connectorErr != nil {
			stdlib.UnregisterConnConfig(registeredConfig)
			return nil, nil, connectorErr
		}
		database = sql.OpenDB(tenantConnector{base: connector, allowMaintenance: mode == postgresMaintenance})
	} else {
		database, err = sql.Open("pgx", registeredConfig)
	}
	if err != nil {
		stdlib.UnregisterConnConfig(registeredConfig)
		return nil, nil, err
	}
	database.SetMaxOpenConns(cfg.MaxOpenConns)
	database.SetMaxIdleConns(cfg.MaxIdleConns)
	database.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	database.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)
	var closeOnce sync.Once
	var closeErr error
	closeDatabase := func() error {
		closeOnce.Do(func() {
			closeErr = database.Close()
			stdlib.UnregisterConnConfig(registeredConfig)
		})
		return closeErr
	}
	return database, closeDatabase, nil
}

func newPostgresConnConfig(cfg config.PostgresConfig, mode postgresPoolMode, observers ...QueryObserver) (*pgx.ConnConfig, error) {
	connConfig, err := pgx.ParseConfig(cfg.DSN)
	if err != nil {
		return nil, err
	}
	// 命令没有加载服务端超时配置。传入零值会关闭运维方已设置的超时。
	if mode != postgresTenantCommand {
		connConfig.RuntimeParams["statement_timeout"] = postgresDuration(cfg.StatementTimeout)
		connConfig.RuntimeParams["lock_timeout"] = postgresDuration(cfg.LockTimeout)
	}
	if cfg.TenantRLSEnabled {
		connConfig.RuntimeParams["edugrade.tenant_id"] = tenantUnscopedSetting
	}
	if len(observers) > 0 {
		connConfig.Tracer = queryTracer{observer: observers[0]}
	}
	return connConfig, nil
}

func postgresDuration(value time.Duration) string {
	return strconv.FormatInt(value.Milliseconds(), 10) + "ms"
}

type queryTraceState struct {
	startedAt time.Time
	operation string
	skip      bool
}

type queryTraceKey struct{}

type queryTracer struct {
	observer QueryObserver
}

func (t queryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	// 单独统计租户绑定请求，包括数据库拒绝的尝试，避免混入业务查询耗时。
	statement := strings.TrimSpace(data.SQL)
	if (statement == setTenantSessionSQL || statement == setTenantTransactionSQL) && t.observer.ObserveRLSContextSwitch != nil {
		t.observer.ObserveRLSContextSwitch()
	}
	roleSetup := strings.EqualFold(statement, "SET ROLE "+tenantRuntimeRole) || strings.EqualFold(statement, "SET LOCAL ROLE "+tenantRuntimeRole)
	if strings.Contains(data.SQL, "set_config('edugrade.tenant_id'") || roleSetup {
		return context.WithValue(ctx, queryTraceKey{}, queryTraceState{skip: true})
	}
	return context.WithValue(ctx, queryTraceKey{}, queryTraceState{
		startedAt: time.Now(),
		operation: sqlOperation(data.SQL),
	})
}

func (t queryTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	state, ok := ctx.Value(queryTraceKey{}).(queryTraceState)
	if !ok {
		return
	}
	if state.skip {
		return
	}
	duration := time.Since(state.startedAt)
	slow := t.observer.SlowThreshold > 0 && duration >= t.observer.SlowThreshold
	outcome := "ok"
	if data.Err != nil {
		outcome = "error"
	}
	if t.observer.Observe != nil {
		t.observer.Observe(state.operation, outcome, duration, slow)
	}
	if slow && t.observer.LogSlow != nil {
		t.observer.LogSlow(ctx, state.operation, duration, data.Err)
	}
}

// 指标只保留操作类别，避免把 SQL 正文中的业务数据带入监控标签。
func sqlOperation(statement string) string {
	fields := strings.Fields(statement)
	if len(fields) == 0 {
		return "unknown"
	}
	operation := strings.ToLower(strings.Trim(fields[0], "();"))
	switch operation {
	case "select", "insert", "update", "delete", "with", "copy", "begin", "commit", "rollback":
		return operation
	default:
		return "other"
	}
}

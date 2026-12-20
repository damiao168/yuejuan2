package server

import (
	"context"
	"database/sql"
	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

func e2ePostgresRouter(db *sql.DB, authOptions ...config.AuthConfig) http.Handler {
	return e2ePostgresRouterWithObjects(db, files.NewMemoryObjectStorage(), authOptions...)
}

func e2ePostgresRouterWithObjects(db *sql.DB, objectStore *files.MemoryObjectStorage, authOptions ...config.AuthConfig) http.Handler {
	return e2ePostgresRouterWithBucket(db, objectStore, "edugrade-story041-e2e", authOptions...)
}

func e2ePostgresRouterWithBucket(db *sql.DB, objectStore files.ReconciliationObjectStorage, bucket string, authOptions ...config.AuthConfig) http.Handler {
	return e2ePostgresRouterWithFileConfig(db, objectStore, e2ePostgresFileConfig(bucket), authOptions...)
}

func e2ePostgresFileConfig(bucket string) config.FileConfig {
	return config.FileConfig{
		Bucket:            bucket,
		MaxUploadBytes:    2 * 1024 * 1024,
		AllowedExtensions: []string{".pdf", ".png", ".jpg", ".jpeg", ".csv", ".docx"},
	}
}

func e2ePostgresRouterWithFileConfig(db *sql.DB, objectStore files.ReconciliationObjectStorage, fileConfig config.FileConfig, authOptions ...config.AuthConfig) http.Handler {
	return e2ePostgresRouterWithResourceHash(db, objectStore, fileConfig, false, authOptions...)
}

func e2ePostgresRouterWithResourceHash(db *sql.DB, objectStore files.ReconciliationObjectStorage, fileConfig config.FileConfig, resourceHashV2 bool, authOptions ...config.AuthConfig) http.Handler {
	return e2ePostgresRouterWithEnvironment(db, objectStore, fileConfig, resourceHashV2, "test", authOptions...)
}

func e2ePostgresRouterWithEnvironment(db *sql.DB, objectStore files.ReconciliationObjectStorage, fileConfig config.FileConfig, resourceHashV2 bool, environment string, authOptions ...config.AuthConfig) http.Handler {
	return e2ePostgresRouterWithPools(db, nil, objectStore, fileConfig, resourceHashV2, environment, false, authOptions...)
}

func e2ePostgresRLSRouter(primary, maintenance *sql.DB) http.Handler {
	return e2ePostgresRLSRouterWithFiles(primary, maintenance, files.NewMemoryObjectStorage(), e2ePostgresFileConfig("edugrade-story041-e2e"))
}

// 真实租户路由只传入两个独立的低权限池。缺少维护池的场景仍要开启 RLS，不能退回所有者连接。
func e2ePostgresRLSRouterWithFiles(primary, maintenance *sql.DB, objects files.ReconciliationObjectStorage, fileConfig config.FileConfig) http.Handler {
	return e2ePostgresRouterWithPools(primary, maintenance, objects, fileConfig, false, "test", true)
}

func e2ePostgresRouterWithPools(db, maintenance *sql.DB, objectStore files.ReconciliationObjectStorage, fileConfig config.FileConfig, resourceHashV2 bool, environment string, tenantRLS bool, authOptions ...config.AuthConfig) http.Handler {
	if err := e2eSeedWorkerAccounts(db); err != nil {
		panic(err)
	}
	cfg := config.Config{
		Service: config.ServiceConfig{Name: "api-gateway-postgres-e2e-test", Environment: environment, ReadinessTimeout: time.Millisecond},
		Auth:    config.AuthConfig{SessionTTL: time.Hour},
		Barcode: config.BarcodeConfig{
			ActiveKeyID: e2eBarcodeKeyring().ActiveKeyID,
			HMACKeys:    e2eBarcodeKeyring().Keys,
		},
		Files:    fileConfig,
		Security: config.SecurityConfig{MaxRequestBodyBytes: 2 * 1024 * 1024, ResourceHashV2: resourceHashV2},
		AIService: config.AIServiceConfig{
			ProviderKey: "local", DeploymentKey: "postgres-e2e", AdapterType: "local_llama_cpp",
			ModelVersion: "postgres-e2e-model", DeploymentRegion: "on_premise", CapabilityProfile: "test",
		},
		ModelSecrets: config.ModelSecretConfig{
			MasterKey:         "postgres-e2e-model-credential-master-key",
			ReviewEvidenceKey: "postgres-e2e-independent-review-evidence-key",
		},
	}
	if len(authOptions) > 0 {
		cfg.Auth = authOptions[0]
	}
	cfg.Postgres.TenantRLSEnabled = tenantRLS
	stores, err := NewPostgresApplicationStores(&Infrastructure{Config: cfg, DB: db, MaintenanceDB: maintenance, ObjectStore: objectStore})
	if err != nil {
		panic(fmt.Sprintf("build production PostgreSQL application stores: %v", err))
	}
	modules, err := NewTransactionalApplicationModules(ApplicationDependencies{
		Config: cfg, ObjectStore: objectStore, DB: db,
	}, stores)
	if err != nil {
		panic(fmt.Sprintf("build production PostgreSQL application modules: %v", err))
	}
	return NewRouterComplete(RouterDependencies{
		Config: cfg, Logger: logger.New(io.Discard, "error"), Modules: modules,
	})
}

func e2eBarcodeKeyring() capture.BarcodeKeyring {
	return capture.BarcodeKeyring{
		ActiveKeyID: "story060-e2e",
		Keys:        map[string][]byte{"story060-e2e": []byte(strings.Repeat("s", 32))},
	}
}

func e2eOpenPostgresTestDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	return e2eOpenPostgresTestDBFromTemplate(t, dsn, "")
}

var frozenPostgresTestTemplate = regexp.MustCompile(`^edugrade_ci_template_[a-f0-9]{32}_test$`)

func e2eOpenStory056Database(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	return e2eOpenMigratedPostgresTestDB(t, dsn)
}

// e2eOpenMigratedPostgresTestDB 供只写独立数据库、直接使用完整架构的用例调用。
// 并行用例各自写入随机克隆库。部分迁移和回滚用例从空库开始，不能使用此入口。
func e2eOpenMigratedPostgresTestDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	template := os.Getenv("EDUGRADE_E2E_FROZEN_TEMPLATE")
	// 点名混跑时只允许指定的顶层测试克隆。完整包仍由调用本夹具的测试选择加入。
	selection := os.Getenv("EDUGRADE_E2E_FROZEN_TESTS")
	testName, _, _ := strings.Cut(t.Name(), "/")
	if template == "" || (selection != "" && !strings.Contains(","+selection+",", ","+testName+",")) {
		db := e2eOpenPostgresTestDB(t, dsn)
		e2eApplyPostgresMigrations(t, db)
		return db
	}
	if !frozenPostgresTestTemplate.MatchString(template) {
		t.Fatal("unexpected frozen PostgreSQL test template")
	}
	t.Parallel()
	return e2eOpenPostgresTestDBFromTemplate(t, dsn, template)
}

func e2eOpenPostgresTestDBFromTemplate(t *testing.T, dsn, template string) *sql.DB {
	t.Helper()
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse PostgreSQL test database URL: %v", err)
	}
	adminConfig := config.Copy()
	adminConfig.Database = "postgres"
	if template != "" {
		// 给物理复制留出检查点等待时间，让 PostgreSQL 先结束超时语句，客户端再放弃连接。
		adminConfig.RuntimeParams["statement_timeout"] = "75s"
	}
	adminDB := stdlib.OpenDB(*adminConfig)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		t.Fatalf("ping PostgreSQL administration database: %v", err)
	}
	databaseName := "edugrade_e2e_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quotedDatabaseName := pgx.Identifier{databaseName}.Sanitize()
	create := "CREATE DATABASE " + quotedDatabaseName
	createCtx := ctx
	cleanupTimeout := 30 * time.Second
	if template != "" {
		var frozen bool
		err := adminDB.QueryRowContext(ctx, `SELECT NOT datallowconn AND pg_get_userbyid(datdba)=current_user
FROM pg_database WHERE datname=$1`, template).Scan(&frozen)
		if err != nil || !frozen {
			_ = adminDB.Close()
			t.Fatalf("PostgreSQL test template must be closed to connections and owned by this test role: %v", err)
		}
		create += " TEMPLATE " + pgx.Identifier{template}.Sanitize() + " STRATEGY WAL_LOG"
		var cancelCreate context.CancelFunc
		createCtx, cancelCreate = context.WithTimeout(context.Background(), 90*time.Second)
		defer cancelCreate()
		cleanupTimeout = 90 * time.Second
	}
	cleanup := func() {
		cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancelCleanup()
		if _, err := adminDB.ExecContext(cleanupCtx, "DROP DATABASE IF EXISTS "+quotedDatabaseName+" WITH (FORCE)"); err != nil {
			t.Errorf("drop isolated PostgreSQL E2E database %s: %v", databaseName, err)
		}
		_ = adminDB.Close()
	}
	if _, err := adminDB.ExecContext(createCtx, create); err != nil {
		if template != "" && e2ePostgresCreateResultUncertain(err) {
			// 超时或断连时，客户端可能错过建库结果。仅尝试删除本次生成的随机库名。
			cleanup()
		} else {
			_ = adminDB.Close()
		}
		t.Fatalf("create isolated PostgreSQL E2E database: %v", err)
	}
	testConfig := config.Copy()
	testConfig.Database = databaseName
	db := stdlib.OpenDB(*testConfig)
	db.SetMaxOpenConns(5)
	db.SetMaxIdleConns(2)
	t.Cleanup(func() {
		_ = db.Close()
		cleanup()
	})
	if template != "" {
		// 连接检查仍限时十秒。克隆等待时间不计入连接检查。
		ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
	}
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping PostgreSQL test database: %v", err)
	}
	return db
}

func e2ePostgresCreateResultUncertain(err error) bool {
	var rejected *pgconn.PgError
	return err != nil && !errors.As(err, &rejected)
}

func e2eApplyPostgresMigrations(t *testing.T, db *sql.DB) {
	e2eApplyPostgresMigrationsThrough(t, db, "")
}

func e2eApplyPostgresMigrationsThrough(t *testing.T, db *sql.DB, lastMigration string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "migrations", "*.sql"))
	if err != nil {
		t.Fatalf("find migrations: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no migrations found for PostgreSQL E2E")
	}
	sort.Strings(files)
	// 此处创建完整历史结构（123 次以上迁移），不只是运行一条查询。
	// 为初始化设置合理时限，避免把磁盘竞争误判为业务操作性能回归。
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS edugrade_e2e_applied_migration (
  name TEXT PRIMARY KEY,
  applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
)`); err != nil {
		t.Fatalf("create E2E migration ledger: %v", err)
	}
	// 每个随机库由一个测试按顺序迁移。一次读取已提交记录，升级时也沿用同一份台账。
	applied := e2eReadPostgresMigrationLedger(t, ctx, db)
	for _, file := range files {
		name := filepath.Base(file)
		if lastMigration != "" && name > lastMigration {
			continue
		}
		if _, exists := applied[name]; exists {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read migration %s: %v", file, err)
		}
		// 正式部署使用 psql -1：一份迁移及其台账必须同事务，表锁和失败回滚才有相同语义。
		if err := e2eApplyMigrationFile(ctx, db, name, string(raw)); err != nil {
			t.Fatalf("apply migration %s: %v", name, err)
		}
	}
}

func e2eReadPostgresMigrationLedger(t *testing.T, ctx context.Context, db *sql.DB) map[string]struct{} {
	t.Helper()
	rows, err := db.QueryContext(ctx, `SELECT name FROM edugrade_e2e_applied_migration`)
	if err != nil {
		t.Fatalf("read E2E migration ledger: %v", err)
	}
	defer rows.Close()
	applied := make(map[string]struct{})
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("read E2E migration ledger entry: %v", err)
		}
		applied[name] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read E2E migration ledger: %v", err)
	}
	return applied
}

func e2eApplyMigrationFile(ctx context.Context, db *sql.DB, name, source string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// pgx 对无参数查询使用简单协议。一次发送整份 SQL，由 PostgreSQL 解析分号和语句边界。
	if _, err := tx.ExecContext(ctx, source); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO edugrade_e2e_applied_migration (name) VALUES ($1)`, name); err != nil {
		return err
	}
	return tx.Commit()
}

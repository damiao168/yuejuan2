package server

import (
	"io"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/logger"
)

func TestInfrastructureMaintenancePoolsPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	// 仅在隔离库内把已提交的 E2E 迁移记录映射为启动预检所读的列，不预填期望版本。
	admin := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, admin)
	if _, err := admin.ExecContext(t.Context(), `CREATE VIEW schema_migration AS SELECT name AS filename FROM edugrade_e2e_applied_migration;
       GRANT SELECT ON schema_migration TO edugrade_tenant_runtime`); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	runtimeDSN := restrictedRuntimeFixtureDSN(t, admin, dsn)
	cfg := config.Config{
		Postgres: config.PostgresConfig{DSN: runtimeDSN, TenantRLSEnabled: true, MaxOpenConns: 10, MaxIdleConns: 5},
		Redis:    config.RedisConfig{Addr: "127.0.0.1:1"},
		MinIO:    config.MinIOConfig{Endpoint: "127.0.0.1:1", AccessKey: "test-access", SecretKey: "test-secret"},
		Files:    config.FileConfig{Bucket: "test-private-assets"},
	}
	logg := logger.New(io.Discard, "error")
	// 网关关闭内嵌 Worker 和指标端口时，平台巡检仍应有独立维护读连接。
	gateway, err := newInfrastructure(ctx, cfg, logg, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gateway.Close)
	if gateway.MaintenanceDB == nil || gateway.DB == gateway.MaintenanceDB || gateway.DB.Stats().MaxOpenConnections != 10 || gateway.MaintenanceDB.Stats().MaxOpenConnections != 4 {
		t.Fatal("gateway must use distinct business and maintenance pools with limits 10 and 4")
	}
	workerView := gateway.forMaintenance()
	if workerView.DB != gateway.MaintenanceDB || workerView.FileReconciler == nil || gateway.FileReconciler != nil {
		t.Fatal("embedded workers must receive maintenance-backed dependencies")
	}
	maintenance := db.WithTenantMaintenance(ctx)
	const query = `SELECT current_setting('edugrade.tenant_id', true), current_user`
	var setting, runtimeRole string
	if err := gateway.DB.QueryRowContext(maintenance, query).Scan(&setting, &runtimeRole); err == nil {
		t.Fatal("gateway business pool accepted maintenance context")
	}
	if err := workerView.DB.QueryRowContext(maintenance, query).Scan(&setting, &runtimeRole); err != nil || setting != "maintenance" || runtimeRole != "edugrade_tenant_runtime" {
		t.Fatalf("embedded worker setting=%q role=%q: %v", setting, runtimeRole, err)
	}
	standalone, err := newInfrastructure(ctx, cfg, logg, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(standalone.Close)
	if standalone.DB != standalone.MaintenanceDB || standalone.DB.Stats().MaxOpenConnections != 4 {
		t.Fatal("standalone worker must use only the bounded maintenance pool")
	}
	if err := standalone.DB.QueryRowContext(maintenance, query).Scan(&setting, &runtimeRole); err != nil || setting != "maintenance" || runtimeRole != "edugrade_tenant_runtime" {
		t.Fatalf("standalone worker setting=%q role=%q: %v", setting, runtimeRole, err)
	}
	t.Log("gateway business=10; separate maintenance=4; standalone worker=4; restricted PostgreSQL runtime role")
}

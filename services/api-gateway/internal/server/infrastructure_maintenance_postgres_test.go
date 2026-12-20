package server

import (
	"io"
	"net/url"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestInfrastructureMaintenancePoolsPostgres(t *testing.T) {
	admin := backendRemediationPostgres(t)
	ctx := t.Context()
	login := "maintenance_pool_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	role := pgx.Identifier{login}.Sanitize()
	password := uuid.NewString()
	// 以非超级用户装配正式连接池。每次只创建和清理本用例的登录角色。
	if _, err := admin.ExecContext(ctx, `CREATE ROLE `+role+` LOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS PASSWORD '`+password+`'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(`DROP ROLE ` + role); err != nil {
			t.Errorf("clean maintenance pool login: %v", err)
		}
	})
	if _, err := admin.ExecContext(ctx, `GRANT edugrade_tenant_runtime TO `+role); err != nil {
		t.Fatal(err)
	}
	dsn, err := url.Parse(strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL")))
	if err != nil || dsn.Host == "" {
		t.Fatal("maintenance pool fixture requires a PostgreSQL URL")
	}
	dsn.User = url.UserPassword(login, password)
	cfg := config.Config{
		Postgres: config.PostgresConfig{DSN: dsn.String(), TenantRLSEnabled: true, MaxOpenConns: 10, MaxIdleConns: 5},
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

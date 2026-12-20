package main

import (
	"context"
	"errors"
	"log"
	"os"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/logger"
)

// 主进程统一管理业务、内部 TLS 和独立指标监听器；退出前先停监听，再释放基础设施。
func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) > 0 && args[0] == "--check-schema-version" {
		if len(args) != 2 {
			log.Print("usage: api-gateway --check-schema-version VERSION")
			return 2
		}
		// 离线检查只读取编译范围，不加载部署配置或连接数据库。
		if err := db.CheckSchemaVersion(args[1]); err != nil {
			log.Print(err)
			return 1
		}
		return 0
	}
	// 未识别的维护命令必须在加载配置和启动监听器前退出，不能误启动业务服务。
	if len(args) > 0 && args[0] != "provision-local-workers" && args[0] != "bootstrap-admin" {
		log.Printf("unknown api-gateway command %q", args[0])
		return 2
	}
	passwordsFromStdin := len(args) == 2 && args[0] == "provision-local-workers" && args[1] == "--passwords-stdin"
	if len(args) > 1 && args[0] == "provision-local-workers" && !passwordsFromStdin {
		log.Print("usage: api-gateway provision-local-workers [--passwords-stdin]")
		return 2
	}
	cfg, err := config.Load(".env")
	if err != nil {
		log.Printf("load config: %v", err)
		return 1
	}

	logg := logger.New(os.Stdout, cfg.Service.LogLevel)
	if len(args) > 0 && args[0] == "provision-local-workers" {
		if err := runProvisionLocalWorkers(context.Background(), cfg, passwordsFromStdin); err != nil {
			details := map[string]any{}
			if errors.Is(err, auth.ErrLocalWorkerProvision) {
				details["reason"] = err.Error()
			}
			logg.Error(context.Background(), "local worker provisioning failed; existing accounts were preserved", details)
			return 1
		}
		logg.Info(context.Background(), "restricted local worker accounts verified", nil)
		return 0
	}
	if len(args) > 0 && args[0] == "bootstrap-admin" {
		if err := runBootstrapAdmin(context.Background(), cfg, logg); err != nil {
			logg.Error(context.Background(), "bootstrap admin failed", map[string]any{"error": err.Error()})
			return 1
		}
		return 0
	}
	if err := runGateway(cfg, logg); err != nil {
		logg.Error(context.Background(), "api gateway stopped unexpectedly", map[string]any{"error": err.Error()})
		return 1
	}
	return 0
}

func runBootstrapAdmin(ctx context.Context, cfg config.Config, logg *logger.Logger) error {
	ctx = db.WithTenantMaintenance(ctx)
	password := os.Getenv("EDUGRADE_BOOTSTRAP_PASSWORD")
	if password == "" {
		return errors.New("EDUGRADE_BOOTSTRAP_PASSWORD is required")
	}
	postgresDB, closePostgres, err := db.OpenMaintenancePostgres(cfg.Postgres)
	if err != nil {
		return err
	}
	defer closePostgres()
	result, err := auth.BootstrapInitialAdmin(ctx, auth.NewPostgresStore(postgresDB), auth.BootstrapAdminInput{
		TenantCode:  os.Getenv("EDUGRADE_BOOTSTRAP_TENANT_CODE"),
		RoleCode:    os.Getenv("EDUGRADE_BOOTSTRAP_ROLE_CODE"),
		Username:    envOrDefault("EDUGRADE_BOOTSTRAP_USERNAME", "platform_admin"),
		DisplayName: envOrDefault("EDUGRADE_BOOTSTRAP_DISPLAY_NAME", "Platform Admin"),
		Password:    password,
	})
	if err != nil {
		return err
	}
	logg.Info(ctx, "bootstrap admin completed", map[string]any{
		"tenant_code": result.TenantCode,
		"username":    result.Username,
		"role_code":   result.RoleCode,
	})
	return nil
}

func envOrDefault(key string, fallback string) string {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	return value
}

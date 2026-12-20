package main

import (
	"context"
	"errors"
	"log"
	"os"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
)

var errTestEnvironmentRequired = errors.New("STORY-060 provisioning requires EDUGRADE_ENV=test")

func main() {
	if err := run(context.Background()); err != nil {
		log.Printf("STORY-060 provisioning failed: %v", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load(".env")
	if err != nil {
		return err
	}
	return provision(ctx, cfg)
}

// 独立测试工具在开库前拒绝非 test 环境；维护上下文只用于准备隔离浏览器验收账号。
func provision(ctx context.Context, cfg config.Config) error {
	if cfg.Service.Environment != "test" {
		return errTestEnvironmentRequired
	}
	ctx = db.WithTenantMaintenance(ctx)
	postgresDB, closePostgres, err := db.OpenMaintenancePostgres(cfg.Postgres)
	if err != nil {
		return err
	}
	defer closePostgres()
	return auth.ProvisionStory060SchoolAdmin(ctx, auth.NewPostgresStore(postgresDB), os.Getenv("EDUGRADE_E2E_SCHOOL_ADMIN_PASSWORD"))
}

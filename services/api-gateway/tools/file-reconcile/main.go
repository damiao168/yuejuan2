package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/files"
)

// 文件对账默认只报告异常。修复模式可处理元数据和过期直传意图，普通资产的待删状态只登记。
func main() {
	envFile := flag.String("env-file", "", "optional dotenv configuration file")
	repair := flag.Bool("repair", false, "repair safe metadata and expired worker upload intents; asset deletion remains report-only")
	batchSize := flag.Int("batch-size", 0, "asset batch size (max 1000)")
	objectLimit := flag.Int("object-limit", 0, "maximum objects to compare (max 10000)")
	staleAfter := flag.Duration("stale-after", 0, "age after which pending state is reported")
	var retentionTenant string
	flag.Func("retention-report-tenant", "read-only report for explicitly expired, unreferenced assets of tenant `UUID`", func(value string) error {
		// 运维变量为空时直接退出，避免落回普通巡检或修复模式。
		if value == "" {
			return errors.New("tenant UUID is required")
		}
		retentionTenant = value
		return nil
	})
	retentionAfter := flag.String("retention-after", "", "asset UUID from the previous retention report page")
	flag.Parse()
	// 即使续页变量为空，显式传入续页参数也不能落回普通巡检。
	flag.Visit(func(arg *flag.Flag) {
		if arg.Name == "retention-after" && retentionTenant == "" {
			fatal(errors.New("-retention-after requires -retention-report-tenant"))
		}
	})
	if retentionTenant != "" && *repair {
		fatal(errors.New("-retention-report-tenant cannot be combined with -repair"))
	}

	cfg, err := config.Load(*envFile)
	if err != nil {
		fatal(err)
	}
	database, closeDatabase, err := db.OpenMaintenancePostgres(cfg.Postgres, db.QueryObserver{})
	if err != nil {
		fatal(err)
	}
	defer closeDatabase()
	if *batchSize == 0 {
		*batchSize = cfg.Files.ReconciliationBatchSize
	}
	ctx, cancel := context.WithTimeout(db.WithTenantMaintenance(context.Background()), 2*time.Hour)
	defer cancel()
	// 留存报告只访问数据库，一页只读一个租户的候选，不打开对象存储或创建修复记录。
	if retentionTenant != "" {
		page, err := files.NewPostgresStore(database).ReportExpiredRetention(ctx, retentionTenant, *retentionAfter, *batchSize)
		if err != nil {
			fatal(err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(page); err != nil {
			fatal(err)
		}
		return
	}
	objects, err := files.NewMinIOObjectStorage(cfg.MinIO)
	if err != nil {
		fatal(err)
	}
	if *objectLimit == 0 {
		*objectLimit = cfg.Files.ReconciliationObjectLimit
	}
	if *staleAfter == 0 {
		*staleAfter = cfg.Files.ReconciliationStaleAfter
	}
	run, err := files.NewReconciler(database, objects).Run(ctx, files.ReconciliationOptions{
		Bucket: cfg.Files.Bucket, BatchSize: *batchSize, ObjectScanLimit: *objectLimit,
		StaleAfter: *staleAfter, Repair: *repair,
	})
	if err != nil {
		fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(run); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	_, _ = fmt.Fprintln(os.Stderr, "file reconciliation failed:", err)
	os.Exit(1)
}

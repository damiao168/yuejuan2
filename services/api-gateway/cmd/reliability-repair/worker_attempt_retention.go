package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const maxWorkerAttemptPreviewBatches = 10

type workerAttemptRetentionReport struct {
	Scanned    int  `json:"scanned"`
	Candidates int  `json:"candidates"`
	HasMore    bool `json:"has_more"`
}

func reportWorkerAttemptRetention(args []string, output, helpOutput io.Writer) error {
	flags := flag.NewFlagSet("report-worker-attempt-retention", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dsn := flags.String("database-url", "", "maintenance PostgreSQL DSN (defaults to EDUGRADE_DATABASE_URL)")
	batches := flags.Int("max-batches", 5, fmt.Sprintf("maximum batches to scan (1–%d, %d rows per batch)",
		maxWorkerAttemptPreviewBatches, workerruntime.MaxAttemptRetentionBatch))
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Read-only counts of worker attempt retention candidates across tenants.")
		fmt.Fprintln(flags.Output(), "Each batch reads its own snapshot. A full last batch sets has_more because there may be more rows.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(helpOutput)
			flags.Usage()
			return nil
		}
		return errors.New("invalid report-worker-attempt-retention flags; see --help")
	}
	// 维护连接可能携带口令，帮助和错误输出只使用预设文案。
	if *dsn == "" {
		*dsn = os.Getenv("EDUGRADE_DATABASE_URL")
	}
	if flags.NArg() != 0 || *dsn == "" || *batches < 1 || *batches > maxWorkerAttemptPreviewBatches {
		return fmt.Errorf("report-worker-attempt-retention requires a database URL and batch count from 1 to %d",
			maxWorkerAttemptPreviewBatches)
	}
	database, closeDatabase, err := db.OpenMaintenancePostgres(config.PostgresConfig{
		DSN: *dsn, TenantRLSEnabled: true, MaxOpenConns: 1, MaxIdleConns: 1,
		StatementTimeout: 4 * time.Second, LockTimeout: 2 * time.Second,
	})
	if err != nil {
		return errors.New("invalid worker attempt retention preview database configuration")
	}
	defer closeDatabase()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	store := workerruntime.NewPostgresStore(database)
	report, err := collectWorkerAttemptRetentionReport(db.WithTenantMaintenance(ctx), store.PreviewSupersededAttempts, *batches)
	if err != nil {
		return errors.New("worker attempt retention preview could not read the maintenance database")
	}
	return json.NewEncoder(output).Encode(report)
}

func collectWorkerAttemptRetentionReport(ctx context.Context,
	preview func(context.Context, *workerruntime.AttemptRetentionCursor, int) (workerruntime.AttemptRetentionPreview, error),
	batches int,
) (workerAttemptRetentionReport, error) {
	var report workerAttemptRetentionReport
	var cursor *workerruntime.AttemptRetentionCursor
	for range batches {
		page, err := preview(ctx, cursor, workerruntime.MaxAttemptRetentionBatch)
		if err != nil {
			// 一批失败就交由运维重跑，避免将不完整的总数输出为成功报告。
			return workerAttemptRetentionReport{}, err
		}
		report.Scanned += page.Scanned
		report.Candidates += page.Candidates
		cursor = page.Next
		if cursor == nil {
			break
		}
	}
	report.HasMore = cursor != nil
	return report, nil
}

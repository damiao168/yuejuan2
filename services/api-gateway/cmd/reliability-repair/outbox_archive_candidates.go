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
	"edugrade-enterprise/services/api-gateway/internal/outbox"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func reportOutboxArchiveCandidates(args []string, output, helpOutput io.Writer) error {
	flags := flag.NewFlagSet("report-outbox-archive-candidates", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dsn := flags.String("database-url", "", "tenant runtime PostgreSQL DSN (defaults to EDUGRADE_DATABASE_URL)")
	tenantFlag := flags.String("tenant-id", "", "required tenant UUID")
	beforeFlag := flags.String("published-before", "", "required exclusive RFC3339 publication cutoff")
	limit := flags.Int("limit", 100, "maximum candidates to report (1–500)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(helpOutput)
			flags.Usage()
			return nil
		}
		return errors.New("invalid report-outbox-archive-candidates flags; see --help")
	}
	// 帮助和参数错误可能回显输入。解析完成后才读取带口令的 DSN，错误只返回诊断类别。
	if *dsn == "" {
		*dsn = os.Getenv("EDUGRADE_DATABASE_URL")
	}
	tenantID, tenantErr := uuid.Parse(*tenantFlag)
	before, beforeErr := time.Parse(time.RFC3339, *beforeFlag)
	if flags.NArg() != 0 || tenantErr != nil || tenantID == uuid.Nil || beforeErr != nil || before.IsZero() ||
		*limit < 1 || *limit > outbox.MaxArchiveCandidateLimit || *dsn == "" {
		return errors.New("report-outbox-archive-candidates requires a database URL, tenant UUID, RFC3339 cutoff and limit from 1 to 500")
	}
	database, closeDatabase, err := db.OpenPostgres(config.PostgresConfig{
		DSN: *dsn, TenantRLSEnabled: true, MaxOpenConns: 1, StatementTimeout: 30 * time.Second, LockTimeout: 2 * time.Second,
	})
	if err != nil {
		return errors.New("invalid outbox report database configuration")
	}
	defer closeDatabase()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	report, err := outbox.NewPostgresStore(database).ReportArchiveCandidates(ctx, tenantID, before, *limit)
	if err != nil {
		var databaseErr *pgconn.PgError
		if errors.As(err, &databaseErr) {
			return fmt.Errorf("outbox report database error (SQLSTATE %s)", databaseErr.Code)
		}
		return errors.New("outbox report database unavailable or tenant runtime login rejected")
	}
	return json.NewEncoder(output).Encode(report)
}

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

	"edugrade-enterprise/services/api-gateway/internal/captureupload"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

func checkCaptureLegacyUploadDrain(args []string, output, helpOutput io.Writer) error {
	flags := flag.NewFlagSet("check-capture-legacy-upload-drain", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	databaseURL := flags.String("database-url", "", "PostgreSQL primary maintenance DSN (defaults to EDUGRADE_DATABASE_URL)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(helpOutput)
			flags.Usage()
			return nil
		}
		return errors.New("invalid check-capture-legacy-upload-drain flags; see --help")
	}
	// 帮助和参数错误可能回显默认值或输入，避免暴露含口令的维护 DSN。
	if *databaseURL == "" {
		*databaseURL = os.Getenv("EDUGRADE_DATABASE_URL")
	}
	if flags.NArg() != 0 || *databaseURL == "" {
		return errors.New("check-capture-legacy-upload-drain requires a database URL")
	}
	databaseConfig, err := pgx.ParseConfig(*databaseURL)
	if err != nil {
		return errors.New("invalid capture upload maintenance database configuration")
	}
	database := stdlib.OpenDB(*databaseConfig)
	defer database.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	status, err := captureupload.NewPostgresStore(database).LegacyUploadDrainStatus(ctx)
	if err != nil {
		var connectErr *pgconn.ConnectError
		if errors.As(err, &connectErr) {
			return errors.New("failed to connect to the capture upload maintenance database")
		}
		var databaseErr *pgconn.PgError
		if errors.As(err, &databaseErr) {
			return fmt.Errorf("capture upload maintenance database error (SQLSTATE %s)", databaseErr.Code)
		}
		return err
	}
	return writeCaptureLegacyUploadDrainStatus(output, status)
}

func writeCaptureLegacyUploadDrainStatus(output io.Writer, status captureupload.LegacyUploadDrainStatus) error {
	drained := status.Drained()
	if err := json.NewEncoder(output).Encode(struct {
		captureupload.LegacyUploadDrainStatus
		LegacyDataDrained bool `json:"legacy_data_drained"`
	}{LegacyUploadDrainStatus: status, LegacyDataDrained: drained}); err != nil {
		return err
	}
	if !drained {
		return errors.New("legacy capture uploads have not drained")
	}
	return nil
}

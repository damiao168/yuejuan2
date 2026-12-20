package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"

	"edugrade-enterprise/services/api-gateway/migrations"
)

var appRolePattern = regexp.MustCompile(`^[A-Za-z0-9_]{1,63}$`)

func main() {
	flags := flag.NewFlagSet("db-migrate", flag.ContinueOnError)
	schemaOnly := flags.Bool("schema-only", false, "apply schema without provisioning an application role")
	printVersion := flags.Bool("schema-version", false, "print the latest embedded schema version without connecting to the database")
	printReceipt := flags.Bool("schema-receipt", false, "print the latest embedded migration filename and SHA-256 without connecting to the database")
	if err := flags.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	if flags.NArg() != 0 {
		log.Print("db-migrate does not accept positional arguments")
		os.Exit(2)
	}
	if *printVersion || *printReceipt {
		if *schemaOnly || (*printVersion && *printReceipt) {
			log.Print("use --schema-version and --schema-receipt separately from each other and --schema-only")
			os.Exit(2)
		}
		if err := printSchemaIdentity(os.Stdout, migrations.Files, *printReceipt); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := readConfig(*schemaOnly)
	if err == nil {
		err = run(ctx, cfg, migrations.Files, log.Writer())
	}
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func printSchemaIdentity(output io.Writer, files fs.FS, receipt bool) error {
	// 版本和校验和与实际迁移共用嵌入清单。相同版本号的其他 SQL 内容不能替代审核过的构件。
	plan, err := readMigrations(files)
	if err != nil {
		return err
	}
	latest := plan[len(plan)-1]
	if receipt {
		return json.NewEncoder(output).Encode(struct {
			Filename string `json:"filename"`
			SHA256   string `json:"sha256"`
		}{Filename: latest.filename, SHA256: latest.checksum})
	}
	_, err = fmt.Fprintln(output, latest.filename[:6])
	return err
}

func readConfig(schemaOnly bool) (migrationConfig, error) {
	dsn, err := readSecret("EDUGRADE_POSTGRES_ADMIN_DSN")
	if err != nil {
		return migrationConfig{}, err
	}
	cfg := migrationConfig{
		dsn:      dsn,
		baseline: strings.TrimSpace(os.Getenv("EDUGRADE_MIGRATION_BASELINE_VERSION")),
	}
	if !schemaOnly {
		password, err := readSecret("EDUGRADE_POSTGRES_APP_PASSWORD")
		if err != nil {
			return migrationConfig{}, err
		}
		cfg.appRole = &appRole{name: os.Getenv("EDUGRADE_POSTGRES_APP_USER"), password: password}
	}
	return cfg, nil
}

// readSecret 拒绝同时配置内联凭据和文件，避免轮换文件后继续使用旧值。
func readSecret(key string) (string, error) {
	value, path := os.Getenv(key), strings.TrimSpace(os.Getenv(key+"_FILE"))
	if path == "" {
		return value, nil
	}
	if value != "" {
		return "", fmt.Errorf("set only one of %s and %s_FILE", key, key)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s_FILE: %w", key, err)
	}
	return strings.TrimRight(string(raw), "\r\n"), nil
}

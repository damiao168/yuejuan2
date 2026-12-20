// prepare-postgres-tests 只为 CI 创建随机测试库；不迁移或删除用户传入的数据库。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

var (
	sharedDatabaseName = regexp.MustCompile(`^edugrade_ci_shared_[a-f0-9]{32}_test$`)
	frozenTemplateName = regexp.MustCompile(`^edugrade_ci_template_[a-f0-9]{32}_test$`)
)

func run() error {
	if os.Getenv("EDUGRADE_REQUIRE_PG_TESTS") != "1" {
		return fmt.Errorf("EDUGRADE_REQUIRE_PG_TESTS=1 is required")
	}
	command := ""
	if len(os.Args) == 2 {
		command = os.Args[1]
	}
	if len(os.Args) > 2 || (command != "" && command != "cleanup" && command != "freeze-template") {
		return fmt.Errorf("usage: prepare-postgres-tests [cleanup|freeze-template]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cfg, err := pgx.ParseConfig(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if err != nil || strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL")) == "" {
		return fmt.Errorf("explicit PostgreSQL test DSN is required")
	}
	target := cfg.Database
	cfg.Database = "postgres"
	admin, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer admin.Close(context.Background())
	if command == "cleanup" {
		if !sharedDatabaseName.MatchString(target) && !frozenTemplateName.MatchString(target) {
			return fmt.Errorf("refusing to remove a database not created by this tool")
		}
		_, err = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{target}.Sanitize()+" WITH (FORCE)")
		return err
	}
	if command == "freeze-template" {
		return createFrozenTemplate(ctx, admin, target)
	}
	// 组织相关用例只连接以 _test 结尾的数据库，保留该保护并继续使用随机名称隔离运行。
	name := "edugrade_ci_shared_" + strings.ReplaceAll(uuid.NewString(), "-", "") + "_test"
	if _, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		return err
	}
	succeeded := false
	defer func() {
		if !succeeded {
			cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if _, err := admin.Exec(cleanup, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
				fmt.Fprintf(os.Stderr, "cleanup random test database %s failed: %v\n", name, err)
			}
		}
	}()
	cfg.Database = name
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	db, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close(context.Background())
	paths, err := filepath.Glob("migrations/*.sql")
	if err != nil || len(paths) == 0 {
		return fmt.Errorf("test migrations not found")
	}
	sort.Strings(paths)
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		tx, err := db.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, string(raw)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("migration %s: %w", filepath.Base(path), err)
		}
		if err = tx.Commit(ctx); err != nil {
			return err
		}
	}
	// pgx 的 ConnString 保留原解析输入，因此显式重写 URL，不能依赖修改 cfg.Database 后的 ConnString。
	if err = writeDatabaseName(name); err != nil {
		return err
	}
	succeeded = true
	return nil
}

func createFrozenTemplate(ctx context.Context, admin *pgx.Conn, source string) error {
	if !sharedDatabaseName.MatchString(source) {
		return fmt.Errorf("template source must be the generated shared test database")
	}
	var owned bool
	if err := admin.QueryRow(ctx, `SELECT pg_get_userbyid(datdba)=current_user FROM pg_database WHERE datname=$1`, source).Scan(&owned); err != nil || !owned {
		return fmt.Errorf("verify ownership of the shared test database")
	}
	// 先迁移一次，再冻结专用副本。后续共享测试继续写原库，模板不允许客户端连接。
	template := "edugrade_ci_template_" + strings.ReplaceAll(uuid.NewString(), "-", "") + "_test"
	quoted := pgx.Identifier{template}.Sanitize()
	_, err := admin.Exec(ctx, "CREATE DATABASE "+quoted+" TEMPLATE "+pgx.Identifier{source}.Sanitize()+" STRATEGY WAL_LOG ALLOW_CONNECTIONS false")
	if err != nil {
		return fmt.Errorf("create frozen PostgreSQL test template: %w", err)
	}
	if err := writeDatabaseName(template); err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, cleanupErr := admin.Exec(cleanup, "DROP DATABASE "+quoted); cleanupErr != nil {
			fmt.Fprintf(os.Stderr, "cleanup PostgreSQL test template %s failed: %v\n", template, cleanupErr)
		}
		return err
	}
	return nil
}

func writeDatabaseName(name string) error {
	return json.NewEncoder(os.Stdout).Encode(struct {
		Database string `json:"database"`
	}{name})
}

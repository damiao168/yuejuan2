package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// 在线外键索引维护工具使用同一个会话锁，避免维护期间同时修改数据库结构。
	migrationLockID = int64(19770428061)
	lockWait        = 2 * time.Minute
	baselineVersion = "000020"
	panelDraftFile  = "000155_subjective_multi_agent_panel.sql"
	panelDraftSHA   = "dfca807d099fe84d1f12d522c232c4120a617d31e2b659cc9e4426ae15c60c23"
	panelCurrentSHA = "82db290ede117015fe4dbd7d5d3c6a7ec1328f2713c9eb4ba2425e66ac82a146"
	panelRepairFile = "000162_subjective_panel_legacy_hardening.sql"
)

var migrationNamePattern = regexp.MustCompile(`^[0-9]{6}_[a-zA-Z0-9_]+\.sql$`)

type migrationConfig struct {
	dsn      string
	baseline string
	appRole  *appRole
}

type appRole struct {
	name     string
	password string
}

type migration struct {
	filename string
	sql      string
	checksum string
}

func run(ctx context.Context, cfg migrationConfig, files fs.FS, output io.Writer) error {
	if strings.TrimSpace(cfg.dsn) == "" {
		return errors.New("EDUGRADE_POSTGRES_ADMIN_DSN or EDUGRADE_POSTGRES_ADMIN_DSN_FILE is required")
	}
	if cfg.baseline != "" && cfg.baseline != baselineVersion {
		return fmt.Errorf("the only supported migration baseline is %s", baselineVersion)
	}
	role := cfg.appRole
	if role != nil {
		if !appRolePattern.MatchString(role.name) || role.name == "edugrade_tenant_runtime" {
			return errors.New("EDUGRADE_POSTGRES_APP_USER has an invalid application role name")
		}
		if len(role.password) < 32 || strings.ContainsRune(role.password, '\x00') {
			return errors.New("PostgreSQL application password must contain at least 32 bytes and no NUL")
		}
	}
	plan, err := readMigrations(files)
	if err != nil {
		return err
	}
	connConfig, err := pgx.ParseConfig(cfg.dsn)
	if err != nil {
		return errors.New("invalid PostgreSQL migration DSN")
	}
	connConfig.RuntimeParams["search_path"] = "public"
	connConfig.RuntimeParams["application_name"] = "edugrade-db-migrate"
	conn, err := pgx.ConnectConfig(ctx, connConfig)
	if err != nil {
		return fmt.Errorf("connect to PostgreSQL migration database: %w", err)
	}
	// 锁与所有迁移使用同一连接。退出或失去连接时 PostgreSQL 释放锁，待提交的事务回滚。
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()

	if role != nil {
		// 授权缓存旁表由内置 pg_database_owner 管理。运行登录不能在 RESET ROLE 后取回库所有者权限。
		var conflicts, hasOwnerPrivileges bool
		if err = conn.QueryRow(ctx, `
SELECT $1 = current_user OR $1 = session_user,
       EXISTS (
         SELECT 1 FROM pg_catalog.pg_roles
         WHERE rolname = $1 AND pg_catalog.pg_has_role(oid, 'pg_database_owner', 'MEMBER')
       )
`, role.name).Scan(&conflicts, &hasOwnerPrivileges); err != nil {
			return fmt.Errorf("check PostgreSQL application identity: %w", err)
		}
		if conflicts {
			return errors.New("PostgreSQL application and migration roles must differ")
		}
		if hasOwnerPrivileges {
			return errors.New("PostgreSQL application role must not have database owner privileges")
		}
	}
	lockCtx, cancel := context.WithTimeout(ctx, lockWait)
	_, err = conn.Exec(lockCtx, `SELECT pg_advisory_lock($1)`, migrationLockID)
	cancel()
	if err != nil {
		return fmt.Errorf("acquire migration advisory lock: %w", err)
	}
	if _, err = conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS public.schema_migration (
		filename text PRIMARY KEY,
		checksum text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now()
	)`); err != nil {
		return fmt.Errorf("create schema migration ledger: %w", err)
	}
	stored, err := readHistory(ctx, conn)
	if err != nil {
		return err
	}
	next, err := validateHistory(plan, stored, output)
	if err != nil {
		return err
	}
	if next == 0 {
		next, err = adoptBaseline(ctx, conn, files, plan, cfg.baseline)
		if err != nil {
			return err
		}
		if next > 0 {
			fmt.Fprintf(output, "baselined through %s\n", plan[next-1].filename)
		}
	}
	for _, item := range plan[next:] {
		fmt.Fprintf(output, "applying %s\n", item.filename)
		// 每份 SQL 和账本记录一起提交。失败时从最后一条已提交记录重试。
		if err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, item.sql); err != nil {
				return err
			}
			return recordMigration(ctx, tx, item)
		}); err != nil {
			return fmt.Errorf("apply %s: %w", item.filename, err)
		}
	}
	if role != nil {
		if err = provisionAppRole(ctx, conn, *role); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) {
				// PostgreSQL 的错误详情可能包含生成的角色语句，日志只记录 SQLSTATE。
				return fmt.Errorf("configure PostgreSQL application role (SQLSTATE %s)", pgErr.Code)
			}
			return fmt.Errorf("configure PostgreSQL application role: %w", err)
		}
	}
	fmt.Fprintf(output, "database schema is at %s\n", plan[len(plan)-1].filename[:6])
	return nil
}

func readMigrations(files fs.FS) ([]migration, error) {
	names, err := fs.Glob(files, "*.sql")
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, errors.New("no embedded database migrations found")
	}
	plan := make([]migration, 0, len(names))
	previousVersion := ""
	for _, name := range names {
		if !migrationNamePattern.MatchString(name) {
			return nil, fmt.Errorf("invalid migration filename %q", name)
		}
		version := name[:6]
		if version == previousVersion {
			return nil, fmt.Errorf("duplicate migration version %s", version)
		}
		raw, err := fs.ReadFile(files, name)
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", name, err)
		}
		plan = append(plan, migration{filename: name, sql: string(raw), checksum: fmt.Sprintf("%x", sha256.Sum256(raw))})
		previousVersion = version
	}
	return plan, nil
}

func readHistory(ctx context.Context, conn *pgx.Conn) (map[string]string, error) {
	rows, err := conn.Query(ctx, `SELECT filename, checksum FROM public.schema_migration`)
	if err != nil {
		return nil, fmt.Errorf("read migration history: %w", err)
	}
	defer rows.Close()
	stored := make(map[string]string)
	for rows.Next() {
		var filename, checksum string
		if err := rows.Scan(&filename, &checksum); err != nil {
			return nil, fmt.Errorf("read migration history entry: %w", err)
		}
		stored[filename] = checksum
	}
	return stored, rows.Err()
}

func validateHistory(plan []migration, stored map[string]string, output io.Writer) (int, error) {
	known := make(map[string]string, len(plan))
	for _, item := range plan {
		known[item.filename] = item.checksum
	}
	for filename, checksum := range stored {
		expected, exists := known[filename]
		if !exists {
			return 0, fmt.Errorf("migration ledger contains %q, which is absent from this release", filename)
		}
		if checksum == expected {
			continue
		}
		// 保留已部署的 000155 草案原始记录，只有包含 000162 加固迁移的发布可识别该校验和。
		if filename == panelDraftFile && checksum == panelDraftSHA && expected == panelCurrentSHA && known[panelRepairFile] != "" {
			fmt.Fprintln(output, "recognized historical 000155 panel schema")
			continue
		}
		return 0, fmt.Errorf("checksum mismatch for applied migration %s", filename)
	}
	// 只能在连续账本后追加。发现缺口时，较新的 SQL 可能已经改变旧迁移的前提。
	for _, item := range plan[:len(stored)] {
		if _, exists := stored[item.filename]; !exists {
			return 0, fmt.Errorf("migration ledger skips %s before a later migration", item.filename)
		}
	}
	return len(stored), nil
}

func adoptBaseline(ctx context.Context, conn *pgx.Conn, files fs.FS, plan []migration, baseline string) (int, error) {
	var legacySchema bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass('public.tenant') IS NOT NULL`).Scan(&legacySchema); err != nil {
		return 0, fmt.Errorf("check for untracked schema: %w", err)
	}
	if !legacySchema {
		return 0, nil
	}
	if baseline != baselineVersion {
		return 0, errors.New("existing schema has no migration history; verify its structure before setting EDUGRADE_MIGRATION_BASELINE_VERSION")
	}
	fingerprint, err := fs.ReadFile(files, "baseline/"+baselineVersion+"_fingerprint.sql")
	if err != nil {
		return 0, fmt.Errorf("read migration baseline fingerprint: %w", err)
	}
	for index, item := range plan {
		if item.filename[:6] != baselineVersion {
			continue
		}
		// 指纹与登记同一事务。指纹不符或连接中断时不会留下不完整的基线。
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(fingerprint)); err != nil {
				return err
			}
			for _, entry := range plan[:index+1] {
				if err := recordMigration(ctx, tx, entry); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return 0, fmt.Errorf("adopt migration baseline %s: %w", baselineVersion, err)
		}
		return index + 1, nil
	}
	return 0, fmt.Errorf("migration baseline %s is absent from this release", baselineVersion)
}

func recordMigration(ctx context.Context, tx pgx.Tx, item migration) error {
	_, err := tx.Exec(ctx, `INSERT INTO public.schema_migration (filename, checksum) VALUES ($1, $2)`, item.filename, item.checksum)
	return err
}

func provisionAppRole(ctx context.Context, conn *pgx.Conn, role appRole) error {
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		const roleAttributes = ` LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS PASSWORD %L`
		var statement string
		// 由 PostgreSQL 引用标识符和口令。改角色与授予运行身份一起提交，避免半配置。
		if err := tx.QueryRow(ctx, `
			SELECT format(
				CASE WHEN EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = $1)
				THEN 'ALTER ROLE %I' ELSE 'CREATE ROLE %I' END || $3::text, $1::text, $2::text
			)`, role.name, role.password, roleAttributes).Scan(&statement); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, statement); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `GRANT edugrade_tenant_runtime TO `+pgx.Identifier{role.name}.Sanitize())
		return err
	})
}

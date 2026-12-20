package main

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestMigratePostgresAppliesAndRechecksEmbeddedRelease(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	roleName := "migration_fixture_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quotedRole := pgx.Identifier{roleName}.Sanitize()
	t.Cleanup(func() {
		if _, err := conn.Exec(context.Background(), "DROP ROLE IF EXISTS "+quotedRole); err != nil {
			t.Errorf("drop fixture role: %v", err)
		}
	})
	cfg.appRole = &appRole{name: roleName, password: strings.Repeat("test", 8) + "'\\%"}
	if err := run(ctx, cfg, migrations.Files, io.Discard); err != nil {
		t.Fatal(err)
	}
	stored, err := readHistory(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := readMigrations(migrations.Files)
	if err != nil || len(stored) != len(plan) {
		t.Fatalf("applied %d of %d migrations: %v", len(stored), len(plan), err)
	}
	var confined bool
	err = conn.QueryRow(ctx, `SELECT rolcanlogin AND NOT (
		rolsuper OR rolcreatedb OR rolcreaterole OR rolinherit OR rolreplication OR rolbypassrls
	) AND pg_has_role(rolname, 'edugrade_tenant_runtime', 'MEMBER')
	FROM pg_roles WHERE rolname = $1`, roleName).Scan(&confined)
	if err != nil || !confined {
		t.Fatalf("expected a confined PostgreSQL application role: %v", err)
	}
	if err = run(ctx, cfg, migrations.Files, io.Discard); err != nil {
		t.Fatalf("retry applied release: %v", err)
	}
	runtime, err := sql.Open("pgx", cfg.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close() })
	if err := db.VerifySchemaVersion(ctx, runtime); err != nil {
		t.Fatalf("gateway rejected the current embedded migration release: %v", err)
	}
	if _, err = conn.Exec(ctx, `UPDATE public.schema_migration SET checksum='tampered' WHERE filename=$1`, plan[0].filename); err != nil {
		t.Fatal(err)
	}
	if err = run(ctx, cfg, migrations.Files, io.Discard); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("runner accepted changed migration history: %v", err)
	}
}

func TestMigratePostgresRollsBackAndRetriesFailedMigration(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	files := fstest.MapFS{
		"000001_first.sql":  {Data: []byte("CREATE TABLE committed_fixture(id int)")},
		"000002_second.sql": {Data: []byte("CREATE TABLE failed_fixture(id int); SELECT 1/0")},
	}
	if err := run(ctx, cfg, files, io.Discard); err == nil || !strings.Contains(err.Error(), "000002_second.sql") {
		t.Fatalf("expected failure in the second migration: %v", err)
	}
	var ledgerCount int
	var rollbackOK bool
	err := conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM public.schema_migration),
		to_regclass('public.committed_fixture') IS NOT NULL AND to_regclass('public.failed_fixture') IS NULL`).Scan(&ledgerCount, &rollbackOK)
	if err != nil || ledgerCount != 1 || !rollbackOK {
		t.Fatalf("first migration should survive while the second rolls back, number applied=%d: %v", ledgerCount, err)
	}
	files["000002_second.sql"].Data = []byte("CREATE TABLE failed_fixture(id int)")
	if err = run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("retry after failed migration: %v", err)
	}
}

func TestMigratePostgresSerializesConcurrentAttempts(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationLockID); err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{"000001_fixture.sql": {Data: []byte("CREATE TABLE lock_fixture(id int)")}}
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(cancelCtx, cfg, files, io.Discard) }()
	// 先确认第二个会话在等锁，再取消它，验证取消时没有建立账本或留下会话锁。
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		err := conn.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE datname=current_database()
			AND application_name='edugrade-db-migrate' AND wait_event='advisory'
		)`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("migration exited before waiting on the advisory lock: %v", err)
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("canceled migration succeeded while another session held the lock")
	}
	var noLedger bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass('public.schema_migration') IS NULL`).Scan(&noLedger); err != nil || !noLedger {
		t.Fatalf("waiting migration changed schema: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, migrationLockID); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("migration did not recover after lock release: %v", err)
	}
}

func TestMigratePostgresRequiresAndAdoptsVerifiedBaseline(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	plan, err := readMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range plan {
		if item.filename[:6] > baselineVersion {
			break
		}
		if _, err = conn.Exec(ctx, item.sql); err != nil {
			t.Fatalf("prepare untracked %s schema: %v", item.filename, err)
		}
	}
	if err = run(ctx, cfg, migrations.Files, io.Discard); err == nil || !strings.Contains(err.Error(), "has no migration history") {
		t.Fatalf("accepted schema without an explicit baseline: %v", err)
	}
	cfg.baseline = baselineVersion
	if err = run(ctx, cfg, migrations.Files, io.Discard); err != nil {
		t.Fatalf("could not adopt verified baseline: %v", err)
	}
	stored, err := readHistory(ctx, conn)
	if err != nil || len(stored) != len(plan) {
		t.Fatalf("applied %d of %d migrations: %v", len(stored), len(plan), err)
	}
}

func migrationTestDatabase(t *testing.T) (context.Context, *pgx.Conn, migrationConfig) {
	t.Helper()
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil || (!strings.HasPrefix(config.Database, "edugrade_ci_shared_") && !strings.HasSuffix(config.Database, "_test")) {
		t.Fatal("migration test requires an explicit isolated test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	server, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close(context.Background()) })
	randomDatabase := "edugrade_migrate_" + strings.ReplaceAll(uuid.NewString(), "-", "") + "_test"
	databaseName := pgx.Identifier{randomDatabase}.Sanitize()
	if _, err = server.Exec(ctx, "CREATE DATABASE "+databaseName+" TEMPLATE template0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// DROP DATABASE 可能等待实例检查点。其他隔离库的迁移也会增加磁盘同步时间。
		cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		if _, err := server.Exec(cleanup, "DROP DATABASE "+databaseName); err != nil {
			t.Errorf("drop migration fixture: %v", err)
		}
	})
	// pgx.Config.ConnString 返回原始串。通过 PostgreSQL URI 补上新库名，同时保留测试实例的连接参数。
	config.Database = randomDatabase
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	// 作为最后一个 DSN 选项，dbname 覆盖原始连接串的数据库名。
	newDSN := fmt.Sprintf("%s dbname=%s", config.ConnString(), randomDatabase)
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		index := strings.IndexByte(dsn, '?')
		if index >= 0 {
			newDSN = dsn + "&dbname=" + randomDatabase
		} else {
			newDSN = dsn + "?dbname=" + randomDatabase
		}
	}
	return ctx, conn, migrationConfig{dsn: newDSN}
}

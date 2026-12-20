package server

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestPostgresE2EMigrationRollsBackFailedFileAndLedger(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for PostgreSQL migration fixture test")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, `CREATE TABLE edugrade_e2e_applied_migration (name text PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}

	const name = "000001_fixture_example.sql"
	// PostgreSQL 解析迁移文件内的嵌套注释和分号。尾部失败时，此前的 DDL 和数据写入都应回滚。
	const source = `
CREATE TABLE fixture_migration_record (value int);
/* outer ; /* inner ; */ */
INSERT INTO fixture_migration_record VALUES (7);`
	assertSQLState := func(err error, want string) {
		t.Helper()
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != want {
			t.Fatalf("SQLSTATE = %v, want %s", err, want)
		}
	}
	assertState := func(relation string, wantRelation bool, wantCount int) {
		t.Helper()
		var exists bool
		var count int
		if err := db.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL, (SELECT count(*) FROM edugrade_e2e_applied_migration WHERE name=$2)`, relation, name).Scan(&exists, &count); err != nil {
			t.Fatal(err)
		}
		if exists != wantRelation || count != wantCount {
			t.Fatalf("%s exists=%t, ledger entries=%d; want %t, %d", relation, exists, count, wantRelation, wantCount)
		}
	}
	assertSQLState(e2eApplyMigrationFile(ctx, db, name, source+` SELECT 1/0;`), "22012")
	assertState("fixture_migration_record", false, 0)
	if err := e2eApplyMigrationFile(ctx, db, name, source); err != nil {
		t.Fatal(err)
	}
	assertState("fixture_migration_record", true, 1)
	var value int
	if err := db.QueryRowContext(ctx, `SELECT value FROM fixture_migration_record`).Scan(&value); err != nil || value != 7 {
		t.Fatalf("committed migration value=%d, error=%v", value, err)
	}
	// 即使文件本身成功，台账写入失败也不能单独保留这次 DDL。
	assertSQLState(e2eApplyMigrationFile(ctx, db, name, `CREATE TABLE fixture_duplicate_record (value int)`), "23505")
	assertState("fixture_duplicate_record", false, 1)
}

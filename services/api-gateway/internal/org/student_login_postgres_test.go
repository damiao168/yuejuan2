package org

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// 000313 和 000315 的微信、会话函数固定访问 public，切换 search_path 不能让它们读到复制表。
// 只有实际调用这些函数的学生账号测试才需要新建数据库。沿用组织测试的连接和库名校验。
func newStudentLoginPostgresFixture(t *testing.T) cohortPostgresFixture {
	t.Helper()
	cfg := orgTestPostgresConfig(t)
	admin := stdlib.OpenDB(*cfg)
	name := "org_student_login_" + strings.ReplaceAll(uuid.NewString(), "-", "") + "_test"
	quoted := pgx.Identifier{name}.Sanitize()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+quoted); err != nil {
		_ = admin.Close()
		t.Fatalf("create isolated student login database: %v", err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 15*time.Second)
		defer done()
		defer admin.Close()
		if _, err := admin.ExecContext(cleanup, "DROP DATABASE "+quoted+" WITH (FORCE)"); err != nil {
			t.Errorf("drop isolated student login database: %v", err)
		}
	})

	owner := cfg.Copy()
	owner.Database = name
	owner.RuntimeParams["search_path"] = "public"
	db := stdlib.OpenDB(*owner)
	t.Cleanup(func() { _ = db.Close() })
	var database string
	if err := db.QueryRowContext(ctx, "SELECT current_database()").Scan(&database); err != nil || database != name {
		t.Fatalf("expected the isolated student login database before migration: %v", err)
	}

	// 每份迁移在独立事务提交，失败时不使用部分迁移的库继续建数。
	paths, err := filepath.Glob(filepath.Join("..", "..", "migrations", "*.sql"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("find student login migrations: %v (count=%d)", err, len(paths))
	}
	slices.Sort(paths)
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, string(raw)); err != nil {
			_ = tx.Rollback()
			t.Fatalf("apply %s: %v", filepath.Base(path), err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit %s: %v", filepath.Base(path), err)
		}
	}
	f := seedCohortPostgresFixture(t, db)
	if _, err := db.ExecContext(ctx, `UPDATE tenant SET code='synthetic-tenant' WHERE id=$1`, f.tenant); err != nil {
		t.Fatal(err)
	}
	seedStudentAccountRole(t, f)
	return f
}

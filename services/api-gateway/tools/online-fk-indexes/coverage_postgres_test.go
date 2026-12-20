package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestPostgresForeignKeyIndexCoveragePlan(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, postgresIndexFixtureConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())

	total, gaps, err := readForeignKeyCoverage(ctx, conn, "public")
	if err != nil || total == 0 {
		t.Fatalf("inspect migrated schema: %d constraints, err=%v", total, err)
	}
	// 新外键必须随迁移建索引，或加入已审核的在线批次。
	specs := plannedForeignKeyIndexes()
	names := make(map[string]bool, len(specs))
	for _, spec := range specs {
		if names[spec.name] {
			t.Errorf("duplicate planned index %s", spec.name)
		}
		names[spec.name] = true
		if err := checkForeignKey(ctx, conn, "public", spec); err != nil {
			t.Errorf("%s: %v", spec.name, err)
		}
	}
	var missingIndexes []indexSpec
	selected := make(map[string]bool)
	for _, gap := range gaps {
		position := slices.IndexFunc(specs, func(spec indexSpec) bool { return coversForeignKey(spec, gap) })
		if position < 0 {
			t.Fatalf("unplanned foreign key %s.%s %v", gap.table, gap.name, gap.columns)
		}
		spec := specs[position]
		if !selected[spec.name] {
			missingIndexes = append(missingIndexes, spec)
			selected[spec.name] = true
		}
	}
	t.Logf("foreign keys: %d total, %d existing, %d planned", total, total-len(gaps), len(gaps))
	assertAppliedForeignKeyCoverage(ctx, t, conn, total, missingIndexes)

	schema := "fk_coverage_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quoted := pgx.Identifier{schema}.Sanitize()
	exec := func(sql string) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + quoted)
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := conn.Exec(cleanup, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	parent, child := quoted+".parent", quoted+".child"
	exec("CREATE TABLE " + parent + " (id int PRIMARY KEY, tenant_id int NOT NULL, UNIQUE(tenant_id,id))")
	exec("CREATE TABLE " + child + " (id int, tenant_id int, deleted_at timestamptz, " +
		"FOREIGN KEY(id) REFERENCES " + parent + "(id), FOREIGN KEY(tenant_id,id) REFERENCES " + parent + "(tenant_id,id))")
	exec("CREATE INDEX ON " + child + " (id,tenant_id) WHERE deleted_at IS NULL")
	exec("CREATE INDEX ON " + child + " (tenant_id) INCLUDE(id)")
	exec("CREATE INDEX ON " + child + " ((id+1),id,tenant_id)")
	total, gaps, err = readForeignKeyCoverage(ctx, conn, schema)
	if err != nil || total != 2 || len(gaps) != 2 {
		t.Fatalf("partial, INCLUDE and expression prefixes must not cover these FKs: total=%d gaps=%v err=%v", total, gaps, err)
	}
	exec("CREATE INDEX ON " + child + " (id,tenant_id)")
	total, gaps, err = readForeignKeyCoverage(ctx, conn, schema)
	if err != nil || total != 2 || len(gaps) != 0 {
		t.Fatalf("reversed composite key with the singleton leading must cover both: total=%d gaps=%v err=%v", total, gaps, err)
	}
}

func assertAppliedForeignKeyCoverage(ctx context.Context, t *testing.T, conn *pgx.Conn, expected int, specs []indexSpec) {
	t.Helper()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := tx.Rollback(ctx); err != nil {
			t.Error(err)
		}
	}()
	// 在已迁移的测试库按正式索引定义实际建索引，再读取 pg_index。事务回滚后不影响其他测试。
	// PostgreSQL 不允许在事务中使用 CONCURRENTLY。在线构建及中断重试由独立用例验证。
	for _, spec := range specs {
		sql := strings.Replace(createIndexSQL("public", spec, trigramOperator{}), "CREATE INDEX CONCURRENTLY ", "CREATE INDEX ", 1)
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatalf("create %s for coverage verification: %v", spec.name, err)
		}
	}
	total, gaps, err := readForeignKeyCoverage(ctx, tx, "public")
	if err != nil || total != expected || len(gaps) != 0 {
		t.Fatalf("apply reviewed foreign key indexes: covered=%d/%d want=%d, gaps=%+v, err=%v", total-len(gaps), total, expected, gaps, err)
	}
	t.Logf("applied foreign key index coverage: %d/%d", total, expected)
}

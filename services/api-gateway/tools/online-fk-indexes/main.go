// online-fk-indexes 在独立会话中分批部署外键与检索索引。
// 它与事务迁移使用同一把锁，但索引构建各自提交，便于中断后继续。
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
)

const migrationLock = int64(19770428061) // 与 Compose 的 db-migrate 一致。

type indexSpec struct {
	name    string
	table   string
	columns []string
	search  *searchIndex
}

// 单列外键放在前导列。答卷切题和 AI 评分同时有租户组合外键，复用同一索引。
var coreIndexes = []indexSpec{
	{name: "idx_answer_segment_submission_page_fk", table: "answer_segment", columns: []string{"submission_page_id", "tenant_id"}},
	{name: "idx_ai_grade_rubric_version_fk", table: "ai_grade", columns: []string{"rubric_version_id", "tenant_id"}},
	{name: "idx_ai_human_disagreement_human_grade_fk", table: "ai_human_disagreement", columns: []string{"human_grade_id"}},
	{name: "idx_answer_sheet_template_library_reference_fk", table: "answer_sheet_template_library", columns: []string{"reference_file_asset_id"}},
}

type indexState string

const (
	indexMissing  indexState = "missing"
	indexInvalid  indexState = "invalid"
	indexReady    indexState = "ready"
	indexConflict indexState = "name_conflict"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv("EDUGRADE_POSTGRES_ADMIN_DSN"), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, dsn string, output io.Writer) error {
	specs := coreIndexes
	coverage := len(args) >= 2 && args[0] == "coverage" &&
		((args[1] == "check" && len(args) == 2) || (args[1] == "apply" && len(args) > 2))
	if len(args) == 2 {
		switch args[0] {
		case "search":
			specs, args = searchIndexes, args[1:]
		case "retention":
			specs, args = retentionIndexes, args[1:]
		}
	}
	if !coverage && (len(args) != 1 || (args[0] != "check" && args[0] != "apply")) {
		return errors.New("usage: online-fk-indexes [search|retention] check|apply, coverage check, or coverage apply <table>... (requires EDUGRADE_POSTGRES_ADMIN_DSN)")
	}
	if strings.TrimSpace(dsn) == "" {
		return errors.New("EDUGRADE_POSTGRES_ADMIN_DSN is required")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		return errors.New("EDUGRADE_POSTGRES_ADMIN_DSN is invalid")
	}
	if config.Database == "" {
		return errors.New("EDUGRADE_POSTGRES_ADMIN_DSN must identify the target database")
	}
	config.RuntimeParams["application_name"] = "edugrade-online-fk-indexes"
	config.RuntimeParams["search_path"] = "pg_catalog"
	// check 的表达式预检查也会读取目标表结构，遇到互斥 DDL 时沿用建索引的等待上限。
	config.RuntimeParams["lock_timeout"] = "5s"
	config.RuntimeParams["statement_timeout"] = "30min"
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return fmt.Errorf("connect to PostgreSQL: %w", err)
	}
	defer conn.Close(ctx)
	if coverage {
		return runForeignKeyCoverage(ctx, conn, "public", args[2:], output)
	}
	return runBatch(ctx, conn, "public", specs, args[0] == "apply", output)
}

func runBatch(ctx context.Context, conn *pgx.Conn, schema string, specs []indexSpec, apply bool, output io.Writer) (err error) {
	if apply {
		// 锁必须由实际执行 DDL 的连接持有，断线后不会留下独立的锁进程。
		var acquired bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, migrationLock).Scan(&acquired); err != nil {
			return fmt.Errorf("acquire migration advisory lock: %w", err)
		}
		if !acquired {
			return errors.New("schema migration or another index batch is active; retry later")
		}
		defer func() {
			if !conn.IsClosed() {
				unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_, unlockErr := conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, migrationLock)
				err = errors.Join(err, unlockErr)
			}
		}()
	}

	trigram, err := resolveTrigram(ctx, conn, specs)
	if err != nil {
		return err
	}
	// 整批核对目标表、外键和同名关系。旧 schema 或名称冲突时，还没有执行任何 DDL。
	states := make([]indexState, len(specs))
	var conflicts error
	for i, spec := range specs {
		if err := checkIndexTarget(ctx, conn, schema, spec); err != nil {
			return fmt.Errorf("%s: %w", spec.name, err)
		}
		state, err := lookupIndex(ctx, conn, schema, spec, trigram)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", spec.name, err)
		}
		states[i] = state
		fmt.Fprintf(output, "%s %s\n", spec.name, state)
		if state == indexConflict || (!apply && state != indexReady) {
			conflicts = errors.Join(conflicts, fmt.Errorf("%s: %s", spec.name, state))
		}
	}
	if conflicts != nil || !apply {
		return conflicts
	}
	if _, err := conn.Exec(ctx, `SELECT set_config('lock_timeout','5s',false), set_config('statement_timeout','30min',false)`); err != nil {
		return fmt.Errorf("set index build timeouts: %w", err)
	}
	if trigram.required && trigram.oid == 0 {
		if _, err := conn.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public`); err != nil {
			return fmt.Errorf("install pg_trgm: %w", err)
		}
		trigram, err = resolveTrigram(ctx, conn, specs)
		if err != nil {
			return err
		}
		if trigram.oid == 0 {
			return errors.New("pg_trgm operator class was not installed")
		}
	}
	for i, spec := range specs {
		if states[i] == indexReady {
			continue
		}
		if err := buildIndex(ctx, conn, schema, spec, states[i], trigram); err != nil {
			return fmt.Errorf("%s: %w", spec.name, err)
		}
		fmt.Fprintf(output, "%s %s\n", spec.name, indexReady)
	}
	return nil
}

func checkIndexTarget(ctx context.Context, conn *pgx.Conn, schema string, spec indexSpec) error {
	if spec.search != nil {
		return checkSearchTarget(ctx, conn, schema, spec)
	}
	return checkForeignKey(ctx, conn, schema, spec)
}

func lookupIndex(ctx context.Context, conn *pgx.Conn, schema string, spec indexSpec, trigram trigramOperator) (indexState, error) {
	if spec.search != nil {
		return inspectSearchIndex(ctx, conn, schema, spec, trigram)
	}
	return inspectIndex(ctx, conn, schema, spec)
}

func checkForeignKey(ctx context.Context, conn *pgx.Conn, schema string, spec indexSpec) error {
	var exists bool
	err := conn.QueryRow(ctx, `SELECT EXISTS (
  SELECT 1 FROM pg_catalog.pg_constraint fk
  JOIN pg_catalog.pg_class t ON t.oid=fk.conrelid
  JOIN pg_catalog.pg_namespace n ON n.oid=t.relnamespace
  WHERE n.nspname=$1 AND t.relname=$2 AND t.relkind='r' AND fk.contype='f'
    AND cardinality(fk.conkey)=cardinality($3::text[])
    AND ARRAY(SELECT a.attname::text FROM pg_catalog.pg_attribute a
      WHERE a.attrelid=t.oid AND a.attnum=ANY(fk.conkey)) @> $3::text[]
)`, schema, spec.table, spec.columns).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("expected foreign key on %s(%s) is absent", spec.table, strings.Join(spec.columns, ", "))
	}
	return nil
}

func inspectIndex(ctx context.Context, conn *pgx.Conn, schema string, spec indexSpec) (indexState, error) {
	var matches, usable bool
	err := conn.QueryRow(ctx, `SELECT COALESCE(idx.relkind='i' AND table_ns.nspname=$1 AND t.relname=$2
         AND am.amname='btree' AND NOT i.indisunique AND i.indpred IS NULL AND i.indexprs IS NULL
         AND i.indnkeyatts=i.indnatts AND i.indnatts=cardinality($4::text[])
         AND ARRAY(SELECT a.attname::text FROM unnest(i.indkey) WITH ORDINALITY AS k(attnum, position)
                   JOIN pg_catalog.pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.attnum
                   ORDER BY k.position)=$4::text[]
         AND NOT EXISTS (SELECT 1 FROM unnest(i.indclass) AS k(opclass)
                         JOIN pg_catalog.pg_opclass c ON c.oid=k.opclass WHERE NOT c.opcdefault), false),
       COALESCE(i.indisvalid AND i.indisready AND i.indislive, false)
  FROM pg_catalog.pg_class idx
  JOIN pg_catalog.pg_namespace idx_ns ON idx_ns.oid=idx.relnamespace
  LEFT JOIN pg_catalog.pg_index i ON i.indexrelid=idx.oid
  LEFT JOIN pg_catalog.pg_class t ON t.oid=i.indrelid
  LEFT JOIN pg_catalog.pg_namespace table_ns ON table_ns.oid=t.relnamespace
  LEFT JOIN pg_catalog.pg_am am ON am.oid=idx.relam
 WHERE idx_ns.nspname=$1 AND idx.relname=$3`, schema, spec.table, spec.name, spec.columns).Scan(&matches, &usable)
	return indexCatalogState(matches, usable, err)
}

func indexCatalogState(matches, usable bool, err error) (indexState, error) {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return indexMissing, nil
	case err != nil:
		return "", err
	case !matches:
		return indexConflict, nil
	case !usable:
		return indexInvalid, nil
	default:
		return indexReady, nil
	}
}

func buildIndex(ctx context.Context, conn *pgx.Conn, schema string, spec indexSpec, state indexState, trigram trigramOperator) error {
	if state == indexInvalid {
		// 中断可能留下不可用的同名索引。只有定义匹配才并发重建，已可用索引直接跳过。
		if _, err := conn.Exec(ctx, `REINDEX INDEX CONCURRENTLY `+pgx.Identifier{schema, spec.name}.Sanitize()); err != nil {
			return fmt.Errorf("rebuild interrupted index: %w", err)
		}
	} else {
		if _, err := conn.Exec(ctx, createIndexSQL(schema, spec, trigram)); err != nil {
			return fmt.Errorf("build index: %w", err)
		}
	}
	state, err := lookupIndex(ctx, conn, schema, spec, trigram)
	if err != nil {
		return err
	}
	if state != indexReady {
		return fmt.Errorf("index did not become ready: %s", state)
	}
	return nil
}

func createIndexSQL(schema string, spec indexSpec, trigram trigramOperator) string {
	name := pgx.Identifier{spec.name}.Sanitize()
	table := pgx.Identifier{schema, spec.table}.Sanitize()
	if spec.search != nil {
		return spec.search.createSQL(name, table, trigram)
	}
	columns := make([]string, len(spec.columns))
	for i, column := range spec.columns {
		columns[i] = pgx.Identifier{column}.Sanitize()
	}
	return fmt.Sprintf(`CREATE INDEX CONCURRENTLY %s ON %s (%s)`, name, table, strings.Join(columns, ", "))
}

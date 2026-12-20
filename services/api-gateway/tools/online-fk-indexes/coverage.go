package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

//go:embed coverage-plan.txt
var coveragePlan string

type uncoveredForeignKey struct {
	table   string
	name    string
	columns []string
}

// 外键触发器会检查已软删除的引用，部分索引不能代替完整索引。
// 等值约束可以交换列顺序，但键列必须连续位于索引前缀，INCLUDE 列不能参与定位。
const foreignKeyCoverageSQL = `SELECT t.relname::text, f.conname::text,
 ARRAY(SELECT a.attname::text
       FROM unnest(f.conkey) WITH ORDINALITY k(attnum,pos)
       JOIN pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.attnum
       ORDER BY k.pos),
 EXISTS (
   SELECT 1 FROM pg_index i JOIN pg_class idx ON idx.oid=i.indexrelid JOIN pg_am am ON am.oid=idx.relam
   WHERE i.indrelid=f.conrelid AND i.indisvalid AND i.indislive AND i.indisready
     AND i.indpred IS NULL AND i.indnkeyatts>=cardinality(f.conkey) AND am.amname='btree'
     AND (i.indkey::smallint[])[0:cardinality(f.conkey)-1] @> f.conkey
     AND NOT EXISTS (
       SELECT 1 FROM unnest(i.indclass,i.indcollation,i.indkey)
         WITH ORDINALITY k(opclass,collation_oid,attnum,pos)
       JOIN pg_opclass c ON c.oid=k.opclass
       JOIN pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.attnum
       WHERE k.pos<=cardinality(f.conkey) AND (NOT c.opcdefault OR k.collation_oid<>a.attcollation)
     )
 )
FROM pg_constraint f JOIN pg_class t ON t.oid=f.conrelid JOIN pg_namespace n ON n.oid=t.relnamespace
WHERE f.contype='f' AND n.nspname=$1 AND f.conparentid=0
ORDER BY t.relname,f.conname`

type foreignKeyCatalog interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func readForeignKeyCoverage(ctx context.Context, conn foreignKeyCatalog, schema string) (int, []uncoveredForeignKey, error) {
	rows, err := conn.Query(ctx, foreignKeyCoverageSQL, schema)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var total int
	var uncovered []uncoveredForeignKey
	for rows.Next() {
		var key uncoveredForeignKey
		var covered bool
		if err := rows.Scan(&key.table, &key.name, &key.columns, &covered); err != nil {
			return 0, nil, err
		}
		total++
		if !covered {
			uncovered = append(uncovered, key)
		}
	}
	return total, uncovered, rows.Err()
}

func plannedForeignKeyIndexes() []indexSpec {
	specs := slices.Clone(coreIndexes)
	for _, line := range strings.Split(coveragePlan, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		// PostgreSQL 标识符上限为 63 字节。哈希保留完整表名和键顺序参与命名，便于跨环境重试。
		table, columns := fields[0], fields[1:]
		digest := sha256.Sum256([]byte(strings.Join(fields, " ")))
		name := fmt.Sprintf("idx_fk_%.36s_%x", table, digest[:8])
		specs = append(specs, indexSpec{name: name, table: table, columns: columns})
	}
	return specs
}

func coversForeignKey(spec indexSpec, key uncoveredForeignKey) bool {
	if spec.table != key.table || len(spec.columns) < len(key.columns) {
		return false
	}
	prefix := spec.columns[:len(key.columns)]
	for _, column := range key.columns {
		if !slices.Contains(prefix, column) {
			return false
		}
	}
	return true
}

func runForeignKeyCoverage(ctx context.Context, conn *pgx.Conn, schema string, tables []string, output io.Writer) error {
	total, missing, err := readForeignKeyCoverage(ctx, conn, schema)
	if err != nil {
		return fmt.Errorf("read foreign key coverage: %w", err)
	}
	if total == 0 {
		return fmt.Errorf("no foreign keys found in schema %s", schema)
	}
	if len(tables) == 0 {
		for _, key := range missing {
			fmt.Fprintf(output, "%s.%s (%s) missing\n", key.table, key.name, strings.Join(key.columns, ", "))
		}
		fmt.Fprintf(output, "foreign key coverage: %d/%d\n", total-len(missing), total)
		if len(missing) != 0 {
			return fmt.Errorf("%d foreign keys lack an eligible index", len(missing))
		}
		return nil
	}
	planned := plannedForeignKeyIndexes()
	for _, table := range tables {
		if !slices.ContainsFunc(planned, func(spec indexSpec) bool { return table == spec.table }) {
			return fmt.Errorf("table %q has no reviewed foreign key index plan", table)
		}
	}
	var selected []indexSpec
	for _, key := range missing {
		if !slices.Contains(tables, key.table) {
			continue
		}
		i := slices.IndexFunc(planned, func(spec indexSpec) bool { return coversForeignKey(spec, key) })
		if i < 0 {
			return fmt.Errorf("unplanned foreign key %s.%s (%s)", key.table, key.name, strings.Join(key.columns, ", "))
		}
		spec := planned[i]
		if !slices.ContainsFunc(selected, func(index indexSpec) bool { return index.name == spec.name }) {
			selected = append(selected, spec)
		}
	}
	if len(selected) == 0 {
		fmt.Fprintln(output, "selected tables have full foreign key index coverage")
		return nil
	}
	if err := runBatch(ctx, conn, schema, selected, true, output); err != nil {
		return err
	}
	_, missing, err = readForeignKeyCoverage(ctx, conn, schema)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(missing, func(key uncoveredForeignKey) bool { return slices.Contains(tables, key.table) }) {
		return errors.New("foreign key coverage is incomplete for selected tables")
	}
	return nil
}

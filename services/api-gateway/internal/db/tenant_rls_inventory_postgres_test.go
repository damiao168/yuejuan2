package db

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestTenantTableRLSDoesNotRegress(t *testing.T) {
	database := openArchitecturePostgres(t)
	// 直接核对迁移后的目录，避免把迁移文本里出现的关键词当成已生效的策略。
	rows, err := database.QueryContext(t.Context(), `
SELECT relation.relname,
       relation.relrowsecurity AND relation.relforcerowsecurity AND EXISTS (
           SELECT 1 FROM pg_catalog.pg_policy AS policy WHERE policy.polrelid=relation.oid
       ) AS protected
FROM pg_catalog.pg_class AS relation
JOIN pg_catalog.pg_namespace AS namespace ON namespace.oid=relation.relnamespace
JOIN pg_catalog.pg_attribute AS attribute ON attribute.attrelid=relation.oid
WHERE namespace.nspname='public' AND relation.relkind IN ('r','p')
  AND attribute.attname='tenant_id' AND attribute.attnum>0 AND NOT attribute.attisdropped
ORDER BY relation.relname::text COLLATE "C"`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()

	var pending []string
	total := 0
	for rows.Next() {
		var name string
		var protected bool
		if err := rows.Scan(&name, &protected); err != nil {
			t.Fatal(err)
		}
		total++
		if !protected {
			pending = append(pending, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if total == 0 {
		t.Fatal("no tenant tables found in the migrated public schema")
	}

	// 待整改清单只记录存量缺口。新缺口立即失败，补齐一张表就应从清单移除。
	baseline, err := os.ReadFile("testdata/tenant-rls-pending.txt")
	if err != nil {
		t.Fatal(err)
	}
	known := strings.Fields(string(baseline))
	if !slices.Equal(pending, known) {
		for _, table := range pending {
			if !slices.Contains(known, table) {
				t.Errorf("tenant table %s lacks enabled, forced row security with a policy", table)
			}
		}
		for _, table := range known {
			if !slices.Contains(pending, table) {
				t.Errorf("remove %s from the pending RLS inventory; it is protected or no longer present", table)
			}
		}
		t.Fatal("pending RLS inventory must match the sorted PostgreSQL catalog")
	}
	t.Logf("tenant table RLS catalog: %d protected, %d pending, %d total", total-len(pending), len(pending), total)
}

// 以网关实际角色复核目录，避免仅靠表标志或待办清单掩盖可绕过 RLS 的连接。
func TestAllTenantTablesHaveRLS(t *testing.T) {
	tx := architecturePostgresTransaction(t)
	ctx := t.Context()
	var total int
	if err := tx.QueryRowContext(ctx, `
SELECT count(*) FROM information_schema.columns c
JOIN pg_catalog.pg_class r ON r.relname=c.table_name AND r.relnamespace='public'::regnamespace
WHERE c.table_schema='public' AND c.column_name='tenant_id' AND r.relkind IN ('r','p')`).Scan(&total); err != nil || total == 0 {
		t.Fatalf("tenant table inventory count=%d err=%v", total, err)
	}
	if _, err := tx.ExecContext(ctx, "SET LOCAL ROLE edugrade_tenant_runtime"); err != nil {
		t.Fatal(err)
	}
	var protected int
	var missing string
	if err := tx.QueryRowContext(ctx, `
WITH inventory AS (
  SELECT r.relname, r.relrowsecurity AND r.relforcerowsecurity AND row_security_active(r.oid)
       AND EXISTS (SELECT FROM pg_catalog.pg_policy p WHERE p.polrelid=r.oid) AS guarded
  FROM pg_catalog.pg_class r
  JOIN pg_catalog.pg_attribute a ON a.attrelid=r.oid
  WHERE r.relnamespace='public'::regnamespace AND r.relkind IN ('r','p')
    AND a.attname='tenant_id' AND a.attnum>0 AND NOT a.attisdropped
)
SELECT count(*) FILTER (WHERE guarded), coalesce(string_agg(relname, ', ' ORDER BY relname) FILTER (WHERE NOT guarded),'')
FROM inventory`).Scan(&protected, &missing); err != nil {
		t.Fatal(err)
	}
	if protected != total || missing != "" {
		t.Fatalf("runtime RLS active on %d/%d tables, missing: %s", protected, total, missing)
	}
	t.Logf("runtime RLS active on %d/%d tenant tables", protected, total)
}

package main

import (
	"context"
	_ "embed"
	"io"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"edugrade-enterprise/services/api-gateway/migrations"
	"github.com/jackc/pgx/v5"
)

//go:embed testdata/auth_grant_cache_seed.sql
var authGrantCacheSeed string

func TestMigratePostgresAuthorizationGrantJournal(t *testing.T) {
	ctx, owner, cfg := migrationTestDatabase(t)
	const previous = "000260_review_quality_tenant_rls.sql"
	const migration = "000261_auth_grant_cache_journal.sql"
	const tenantID = "03100000-0000-4000-8000-000000000011"
	const userID = "03100000-0000-4000-8000-000000000021"
	const tokenHash = "grant-ledger-session"

	plan, err := readMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, item := range plan {
		if item.filename >= migration {
			break
		}
		files[item.filename] = &fstest.MapFile{Data: []byte(item.sql)}
	}
	if err = run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("apply through 000260: %v", err)
	}
	assertLedger := func(want string) {
		t.Helper()
		var latest string
		if err := owner.QueryRow(ctx, `SELECT max(filename) FROM public.schema_migration`).Scan(&latest); err != nil || latest != want {
			t.Fatalf("last migration=%q, want=%q, err=%v", latest, want, err)
		}
	}
	exec := func(conn *pgx.Conn, statement string) {
		t.Helper()
		if _, err := conn.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	assertLedger(previous)
	exec(owner, authGrantCacheSeed)
	body, err := migrations.Files.ReadFile(migration)
	if err != nil {
		t.Fatal(err)
	}
	files[migration] = &fstest.MapFile{Data: body}
	if err = run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("upgrade populated 000260 database: %v", err)
	}
	assertLedger(migration)

	reader, err := pgx.Connect(ctx, cfg.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close(ctx) }()
	exec(reader, `SET ROLE edugrade_tenant_runtime; SET edugrade.tenant_id = 'unscoped'`)

	const compactFunction = "public.auth_compact_grant_journal(integer)"
	const lookupFunction = "public.auth_grant_cache_metadata(text,uuid,uuid,uuid,text,timestamptz)"
	var protected bool
	err = reader.QueryRow(ctx, `
SELECT has_function_privilege(current_user, $1, 'EXECUTE')
   AND NOT has_function_privilege(current_user, $2, 'EXECUTE')
   AND NOT has_function_privilege(current_user, 'public.auth_record_grant_change()', 'EXECUTE')
   AND NOT has_table_privilege(current_user, 'public.auth_grant_journal', 'SELECT, INSERT, UPDATE, DELETE, TRUNCATE')
   AND NOT has_table_privilege(current_user, 'public.auth_grant_epoch', 'SELECT, INSERT, UPDATE, DELETE, TRUNCATE')
   AND NOT pg_has_role(current_user, 'pg_database_owner', 'MEMBER')
   AND (SELECT count(*) = 2 FROM pg_class AS c WHERE c.oid IN (
     'public.auth_grant_journal'::regclass, 'public.auth_grant_epoch'::regclass) AND c.relforcerowsecurity)
   AND (SELECT count(*) = 3 FROM pg_proc AS p WHERE p.oid IN (
     $1::regprocedure, $2::regprocedure, 'public.auth_record_grant_change()'::regprocedure)
     AND p.proowner = 'pg_database_owner'::regrole)
`, lookupFunction, compactFunction).Scan(&protected)
	if err != nil || !protected {
		t.Fatalf("unexpected grant journal privileges, protected=%v, err=%v", protected, err)
	}

	type metadata struct {
		generation *string
		snapshot   *string
		capturedAt *time.Time
		hit        bool
	}
	lookup := func(conn *pgx.Conn, token, tenant string, previous metadata) metadata {
		t.Helper()
		var current metadata
		err := conn.QueryRow(ctx, `
SELECT generation::text, snapshot, captured_at, cache_hit
FROM public.auth_grant_cache_metadata($1, $2::uuid, $3::uuid, $4::uuid, $5, $6)
`, token, tenant, userID, previous.generation, previous.snapshot, previous.capturedAt).
			Scan(&current.generation, &current.snapshot, &current.capturedAt, &current.hit)
		if err != nil {
			t.Fatal(err)
		}
		return current
	}
	expectMiss := func(previous metadata) metadata {
		t.Helper()
		current := lookup(reader, tokenHash, tenantID, previous)
		if current.hit || current.generation == nil || current.snapshot == nil || current.capturedAt == nil {
			t.Fatalf("expected a fresh projection snapshot, got %+v", current)
		}
		return current
	}
	expectHit := func(previous metadata) {
		t.Helper()
		current := lookup(reader, tokenHash, tenantID, previous)
		if !current.hit || current.generation == nil || current.snapshot != nil || current.capturedAt != nil {
			t.Fatalf("expected reuse without extending capture time, got %+v", current)
		}
	}
	expectFallback := func(conn *pgx.Conn, token string, previous metadata) {
		t.Helper()
		current := lookup(conn, token, tenantID, previous)
		if current.hit || current.generation != nil || current.snapshot != nil || current.capturedAt != nil {
			t.Fatalf("expected an empty metadata row for SQL fallback, got %+v", current)
		}
	}

	initial := expectMiss(metadata{})
	expectHit(initial)
	const wrongTenant = "03100000-0000-4000-8000-000000000012"
	if current := lookup(reader, tokenHash, wrongTenant, initial); current.hit || current.snapshot == nil {
		t.Fatalf("candidate with incorrect tenant was not replaced, got %+v", current)
	}
	expectFallback(reader, "unknown-session", initial)
	exec(reader, `SET edugrade.tenant_id = '03100000-0000-4000-8000-000000000012'`)
	expectFallback(reader, tokenHash, initial)
	exec(reader, `SET edugrade.tenant_id = 'unscoped'`)
	oldCapture := initial.capturedAt.Add(-time.Minute)
	expectMiss(metadata{generation: initial.generation, snapshot: initial.snapshot, capturedAt: &oldCapture})
	malformed := "not a PostgreSQL snapshot"
	expectMiss(metadata{generation: initial.generation, snapshot: &malformed, capturedAt: initial.capturedAt})

	// 较小的事务号先分配但后提交。较大的事务号可见时取得的快照仍须识别后续提交。
	exec(owner, `
BEGIN;
SET LOCAL ROLE edugrade_tenant_runtime;
SET LOCAL edugrade.tenant_id = '03100000-0000-4000-8000-000000000011';
UPDATE public.permission SET code = 'exam:grant-ledger-late' WHERE code = 'exam:grant-ledger-left';
`)
	expectHit(initial)
	expectFallback(owner, tokenHash, initial)
	exec(reader, `UPDATE public.permission SET code = 'exam:grant-ledger-early' WHERE code = 'exam:grant-ledger-right'`)
	partial := expectMiss(initial)
	expectHit(partial)
	exec(owner, `COMMIT`)
	latest := expectMiss(partial)
	expectHit(latest)

	exec(owner, `
BEGIN;
UPDATE public.user_role SET data_scope = '{"scope":"self"}'
WHERE user_id = '03100000-0000-4000-8000-000000000021';
ROLLBACK;
`)
	expectHit(latest)

	// 用函数所有者验证清理走自身 ACL 和 FORCE RLS，避免测试管理员跳过策略。
	exec(owner, `SET ROLE pg_database_owner`)
	var deleted int
	if err = owner.QueryRow(ctx, `SELECT public.auth_compact_grant_journal(1)`).Scan(&deleted); err != nil || deleted != 1 {
		t.Fatalf("bounded cleanup deleted=%d, err=%v", deleted, err)
	}
	exec(owner, `RESET ROLE`)
	rotated := expectMiss(latest)
	if *rotated.generation == *latest.generation {
		t.Fatal("cleanup retained the old cache generation")
	}

	exec(owner, `UPDATE public.auth_session SET expires_at = statement_timestamp() WHERE token_hash = 'grant-ledger-session'`)
	expectFallback(reader, tokenHash, rotated)
}

func TestMigratePostgresRejectsDatabaseOwnerAsApplicationRole(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	const ownerRolePrefix = "grant_cache_db_owner_"
	roleName := ownerRolePrefix + strings.TrimPrefix(conn.Config().Database, "edugrade_migrate_")
	role := pgx.Identifier{roleName}.Sanitize()
	dbName := pgx.Identifier{conn.Config().Database}.Sanitize()
	var originalOwner string
	if err := conn.QueryRow(ctx, `SELECT current_user`).Scan(&originalOwner); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "CREATE ROLE "+role+" NOLOGIN NOSUPERUSER NOBYPASSRLS"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := conn.Exec(cleanup, "ALTER DATABASE "+dbName+" OWNER TO "+pgx.Identifier{originalOwner}.Sanitize()); err != nil {
			t.Errorf("restore fixture database owner: %v", err)
		}
		if _, err := conn.Exec(cleanup, "DROP ROLE "+role); err != nil {
			t.Errorf("drop fixture database owner: %v", err)
		}
	})
	if _, err := conn.Exec(ctx, "ALTER DATABASE "+dbName+" OWNER TO "+role); err != nil {
		t.Fatal(err)
	}

	// 库的所有者不必是执行迁移的管理员。拒绝将另一位库所有者配置成网关登录。
	cfg.appRole = &appRole{name: roleName, password: strings.Repeat("x", 32)}
	plan := fstest.MapFS{"000001_fixture.sql": &fstest.MapFile{Data: []byte("SELECT 1")}}
	err := run(ctx, cfg, plan, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "application role must not have database owner privileges") {
		t.Fatalf("database owner accepted as application role, err=%v", err)
	}
}

package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

type tenantSQLRecorder struct {
	mu      sync.Mutex
	queries []string
}

func (r *tenantSQLRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	r.mu.Lock()
	r.queries = append(r.queries, data.SQL)
	r.mu.Unlock()
	return ctx
}

func (*tenantSQLRecorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (r *tenantSQLRecorder) reset() {
	r.mu.Lock()
	r.queries = nil
	r.mu.Unlock()
}

func (r *tenantSQLRecorder) scopeQueries() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var result []string
	for _, query := range r.queries {
		if strings.Contains(query, "set_config('edugrade.tenant_id'") || strings.HasPrefix(query, "SET ") {
			result = append(result, query)
		}
	}
	return result
}

func openTenantContextFixture(t *testing.T, allowMaintenance bool) (*sql.DB, *tenantSQLRecorder, string) {
	t.Helper()
	dsn := os.Getenv("EDUGRADE_TENANT_RLS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_TENANT_RLS_TEST_DATABASE_URL is required")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || (!strings.HasPrefix(cfg.Database, "edugrade_ci_shared_") && !strings.HasSuffix(cfg.Database, "_test")) {
		t.Fatal("tenant-context fixture requires an explicit isolated test database")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	schema, login := "tenant_context_"+suffix, "tenant_login_"+suffix
	password := uuid.NewString()
	// 运行角色沿用迁移创建的集群角色；只创建并清理本测试独占的登录、schema 和表。
	if _, err = admin.ExecContext(ctx, `CREATE ROLE `+login+` LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD '`+password+`'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := admin.ExecContext(cleanupCtx, `DROP SCHEMA IF EXISTS `+schema+` CASCADE`); err != nil {
			t.Errorf("clean tenant-context schema: %v", err)
		}
		if _, err := admin.ExecContext(cleanupCtx, `DROP ROLE `+login); err != nil {
			t.Errorf("clean tenant-context login: %v", err)
		}
	})
	for _, statement := range []string{
		`GRANT ` + tenantRuntimeRole + ` TO ` + login,
		`CREATE SCHEMA ` + schema,
		`CREATE TABLE ` + schema + `.fixture(tenant_id text NOT NULL, value text NOT NULL)`,
		`INSERT INTO ` + schema + `.fixture VALUES ('tenant-a','alpha'),('tenant-b','beta')`,
		`ALTER TABLE ` + schema + `.fixture ENABLE ROW LEVEL SECURITY`,
		`ALTER TABLE ` + schema + `.fixture FORCE ROW LEVEL SECURITY`,
		`CREATE POLICY tenant_scope ON ` + schema + `.fixture USING (tenant_id=current_setting('edugrade.tenant_id',true) OR current_setting('edugrade.tenant_id',true)='maintenance')`,
		`GRANT USAGE ON SCHEMA ` + schema + ` TO ` + tenantRuntimeRole,
		`GRANT SELECT,INSERT ON ` + schema + `.fixture TO ` + tenantRuntimeRole,
	} {
		if _, err = admin.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	recorder := &tenantSQLRecorder{}
	cfg.User, cfg.Password, cfg.Tracer = login, password, recorder
	database := sql.OpenDB(tenantConnector{base: stdlib.GetConnector(*cfg), allowMaintenance: allowMaintenance})
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = database.Close() })
	return database, recorder, schema + ".fixture"
}

func requireTenantFixtureValues(t *testing.T, row *sql.Row, want string) {
	t.Helper()
	var values string
	if err := row.Scan(&values); err != nil || values != want {
		t.Fatalf("visible tenant values=%q, want=%q, error=%v", values, want, err)
	}
}

func requireTenantTxScopeCleared(t *testing.T, conn *sql.Conn) {
	t.Helper()
	if err := conn.Raw(func(raw any) error {
		c := raw.(*tenantScopedConn)
		if c.tx != nil {
			return errors.New("transaction scope remains pinned")
		}
		var setting, role string
		err := c.pgx.Conn().QueryRow(t.Context(), `SELECT coalesce(current_setting('edugrade.tenant_id',true),''),current_user`).Scan(&setting, &role)
		if err == nil && (setting == "tenant-a" || setting == "tenant-b" || setting == tenantMaintenanceSetting || role != tenantRuntimeRole) {
			return errors.New("transaction-local tenant escaped or the connection lost its fixed runtime role")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTenantTransactionScopePostgres(t *testing.T) {
	database, recorder, table := openTenantContextFixture(t, true)
	ctx := t.Context()
	tenantA := WithTenant(ctx, "tenant-a")
	tenantB := WithTenant(ctx, "tenant-b")
	maintenance := WithTenantMaintenance(ctx)
	query := `SELECT coalesce(string_agg(value,',' ORDER BY value),'') FROM ` + table
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got := recorder.scopeQueries(); len(got) != 1 || got[0] != "SET ROLE "+tenantRuntimeRole {
		t.Fatalf("connection runtime role setup=%v", got)
	}
	recorder.reset()
	tx, err := conn.BeginTx(tenantA, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var role, setting string
	if err := tx.QueryRowContext(ctx, `SELECT current_user,current_setting('edugrade.tenant_id',true)`).Scan(&role, &setting); err != nil || role != tenantRuntimeRole || setting != "tenant-a" {
		t.Fatalf("transaction identity role=%q, tenant=%q: %v", role, setting, err)
	}
	for range 5 {
		requireTenantFixtureValues(t, tx.QueryRowContext(ctx, query), "alpha")
		requireTenantFixtureValues(t, tx.QueryRowContext(tenantA, query), "alpha")
	}
	if got := recorder.scopeQueries(); len(got) != 1 || got[0] != setTenantTransactionSQL {
		t.Fatalf("scope setup for ten tenant reads=%v", got)
	}
	t.Log("Established connection, ten tenant reads: SET ROLE=0, set_config=1")
	recorder.reset()
	for _, other := range []context.Context{tenantB, maintenance, WithTenant(ctx, "")} {
		if err := tx.QueryRowContext(other, query).Scan(new(string)); !errors.Is(err, errTenantTransactionScope) {
			t.Fatalf("query accepted changed tenant: %v", err)
		}
		if _, err := tx.ExecContext(other, `SELECT 1`); !errors.Is(err, errTenantTransactionScope) {
			t.Fatalf("exec accepted changed tenant: %v", err)
		}
		if stmt, err := tx.PrepareContext(other, query); !errors.Is(err, errTenantTransactionScope) {
			if stmt != nil {
				_ = stmt.Close()
			}
			t.Fatalf("prepare accepted changed tenant: %v", err)
		}
	}
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	requireTenantFixtureValues(t, stmt.QueryRow(), "alpha")
	if err := stmt.QueryRowContext(tenantB).Scan(new(string)); !errors.Is(err, errTenantTransactionScope) {
		t.Fatalf("prepared query accepted changed tenant: %v", err)
	}
	if _, err := stmt.ExecContext(maintenance); !errors.Is(err, errTenantTransactionScope) {
		t.Fatalf("prepared exec accepted changed tenant: %v", err)
	}
	if err := stmt.Close(); err != nil {
		t.Fatal(err)
	}
	if got := recorder.scopeQueries(); len(got) != 0 {
		t.Fatalf("transaction repeated tenant setup: %v", got)
	}
	// 被拒绝的切换不能让事务失效，也不能改变先前固定的租户。
	requireTenantFixtureValues(t, tx.QueryRowContext(ctx, query), "alpha")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	requireTenantTxScopeCleared(t, conn)

	for _, test := range []struct {
		name   string
		scope  context.Context
		values string
	}{
		{"tenant-b read-only", tenantB, "beta"},
		{"maintenance read-only", maintenance, "alpha,beta"},
		{"unscoped read-only", ctx, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			tx, err := conn.BeginTx(test.scope, &sql.TxOptions{ReadOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			requireTenantFixtureValues(t, tx.QueryRowContext(ctx, query), test.values)
			var readOnly string
			if err := tx.QueryRowContext(ctx, `SHOW transaction_read_only`).Scan(&readOnly); err != nil || readOnly != "on" {
				t.Fatalf("read-only transaction setting=%q: %v", readOnly, err)
			}
			if test.scope == tenantB {
				// 写入触发 PostgreSQL 的只读事务错误；回滚后下一次事务仍须使用自己的身份。
				_, err := tx.ExecContext(ctx, `INSERT INTO `+table+` VALUES ('tenant-b','blocked')`)
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "25006" {
					t.Fatalf("read-only transaction accepted write: %v", err)
				}
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			requireTenantTxScopeCleared(t, conn)
		})
	}
	// 同租户的会话查询和事务都能重用成功绑定的设置。无作用域借用仍须看不到数据。
	recorder.reset()
	requireTenantFixtureValues(t, conn.QueryRowContext(tenantA, query), "alpha")
	requireTenantFixtureValues(t, conn.QueryRowContext(tenantA, query), "alpha")
	tx, err = conn.BeginTx(tenantA, nil)
	if err != nil {
		t.Fatal(err)
	}
	requireTenantFixtureValues(t, tx.QueryRowContext(ctx, query), "alpha")
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := recorder.scopeQueries(); len(got) != 1 || got[0] != setTenantSessionSQL {
		t.Fatalf("same-tenant queries redundantly bound scope: %v", got)
	}
	// 另一租户仅在事务内可见，结束后原会话租户继续复用且无需重新绑定。
	recorder.reset()
	tx, err = conn.BeginTx(tenantB, nil)
	if err != nil {
		t.Fatal(err)
	}
	requireTenantFixtureValues(t, tx.QueryRowContext(ctx, query), "beta")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	requireTenantFixtureValues(t, conn.QueryRowContext(tenantA, query), "alpha")
	if got := recorder.scopeQueries(); len(got) != 1 || got[0] != setTenantTransactionSQL {
		t.Fatalf("cross-tenant transaction changed cached session scope: %v", got)
	}
	requireTenantFixtureValues(t, conn.QueryRowContext(tenantB, query), "beta")
	requireTenantFixtureValues(t, conn.QueryRowContext(WithTenant(ctx, tenantMaintenanceSetting), query), "")
	requireTenantFixtureValues(t, conn.QueryRowContext(ctx, query), "")
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	requireTenantFixtureValues(t, database.QueryRowContext(tenantA, query), "alpha")
	recorder.reset()
	requireTenantFixtureValues(t, database.QueryRowContext(tenantA, query), "alpha")
	if got := recorder.scopeQueries(); len(got) != 0 {
		t.Fatalf("same-tenant pool reborrow redundantly bound scope: %v", got)
	}
	requireTenantFixtureValues(t, database.QueryRowContext(maintenance, query), "alpha,beta")
	recorder.reset()
	conn, err = database.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Raw(func(raw any) error {
		c := raw.(*tenantScopedConn)
		return c.pgx.Conn().QueryRow(ctx, `SELECT current_setting('edugrade.tenant_id',true)`).Scan(&setting)
	}); err != nil || setting != tenantUnscopedSetting {
		t.Fatalf("reborrowed connection retained maintenance scope %q: %v", setting, err)
	}
	if got := recorder.scopeQueries(); len(got) != 1 || got[0] != setTenantSessionSQL {
		t.Fatalf("maintenance scope reset=%v", got)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []context.Context{maintenance, tenantA, ctx, tenantB, ctx} {
		want := "alpha"
		if scope == maintenance {
			want = "alpha,beta"
		} else if scope == ctx {
			want = ""
		} else if scope == tenantB {
			want = "beta"
		}
		requireTenantFixtureValues(t, database.QueryRowContext(scope, query), want)
	}
}

func TestTenantBusinessPoolRejectsMaintenanceScopePostgres(t *testing.T) {
	database, recorder, table := openTenantContextFixture(t, false)
	ctx := t.Context()
	tenant := WithTenant(ctx, "tenant-a")
	maintenance := WithTenantMaintenance(ctx)
	query := `SELECT coalesce(string_agg(value,',' ORDER BY value),'') FROM ` + table
	requireTenantFixtureValues(t, database.QueryRowContext(tenant, query), "alpha")
	recorder.reset()
	if err := database.QueryRowContext(maintenance, query).Scan(new(string)); !errors.Is(err, errTenantMaintenancePool) {
		t.Fatalf("business pool query accepted maintenance: %v", err)
	}
	if tx, err := database.BeginTx(maintenance, nil); !errors.Is(err, errTenantMaintenancePool) {
		if tx != nil {
			_ = tx.Rollback()
		}
		t.Fatalf("business pool transaction accepted maintenance: %v", err)
	}
	if got := recorder.scopeQueries(); len(got) != 0 {
		t.Fatalf("rejected maintenance touched database scope: %v", got)
	}
	requireTenantFixtureValues(t, database.QueryRowContext(tenant, query), "alpha")
	requireTenantFixtureValues(t, database.QueryRowContext(ctx, query), "")
}

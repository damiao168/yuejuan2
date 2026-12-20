package db

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/stdlib"
)

type tenantContextKey struct{}
type tenantMaintenanceContextKey struct{}

const tenantRuntimeRole = "edugrade_tenant_runtime"
const tenantUnscopedSetting = "unscoped"
const tenantMaintenanceSetting = "maintenance"
const setTenantSessionSQL = `SELECT set_config('edugrade.tenant_id',$1,false)`
const setTenantTransactionSQL = `SELECT set_config('edugrade.tenant_id',$1,true)`

var errTenantTransactionScope = errors.New("tenant scope cannot change within a transaction")
var errTenantMaintenancePool = errors.New("cross-tenant maintenance requires the maintenance pool")

// WithTenant 为数据库操作绑定租户。跨租户请求须先在业务入口校验目标租户授权。
// 新建事务和非事务操作缺少作用域时，RLS 拒绝放行；已有事务可沿用 BeginTx 固定的作用域。
func WithTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, tenantContextKey{}, tenantID)
}

// WithTenantMaintenance 显式标记内部维护操作，须配合独立维护池。普通请求由 auth.WithUser 绑定租户。
// 平台巡检状态完成权限检查后，由专用只读依赖在自己的事务中切换作用域。
func WithTenantMaintenance(ctx context.Context) context.Context {
	return context.WithValue(ctx, tenantMaintenanceContextKey{}, true)
}

func TenantFromContext(ctx context.Context) (string, bool) {
	tenantID, ok := ctx.Value(tenantContextKey{}).(string)
	return tenantID, ok && tenantID != ""
}

func tenantSettingFromContext(ctx context.Context) string {
	if tenantID, ok := TenantFromContext(ctx); ok {
		// 维护标记只能来自进程内部的维护上下文，不能由租户标识取得。
		if tenantID == tenantMaintenanceSetting {
			return tenantUnscopedSetting
		}
		return tenantID
	}
	if maintenance, _ := ctx.Value(tenantMaintenanceContextKey{}).(bool); maintenance {
		return tenantMaintenanceSetting
	}
	return tenantUnscopedSetting
}

type tenantConnector struct {
	base             driver.Connector
	allowMaintenance bool
}

func (c tenantConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.base.Connect(ctx)
	if err != nil {
		return nil, err
	}
	pgxConn, ok := conn.(*stdlib.Conn)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("tenant RLS requires the pgx stdlib driver")
	}
	var superuser, bypassRLS, databaseOwner bool
	if err := pgxConn.Conn().QueryRow(ctx, `
SELECT rolsuper, rolbypassrls, pg_has_role(oid, 'pg_database_owner', 'MEMBER')
FROM pg_roles WHERE rolname=SESSION_USER
`).Scan(&superuser, &bypassRLS, &databaseOwner); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("verify tenant RLS database identity: %w", err)
	}
	if superuser || bypassRLS {
		_ = conn.Close()
		return nil, fmt.Errorf("tenant RLS requires a non-superuser database login without BYPASSRLS")
	}
	// 数据库所有者可以修改授权标记和缓存世代，网关及 Worker 的运行连接必须与所有者分离。
	if databaseOwner {
		_ = conn.Close()
		return nil, fmt.Errorf("tenant RLS requires a database login distinct from the database owner")
	}
	// 连接存续期间固定运行角色，事务结束只恢复事务局部的租户设置。
	if _, err := pgxConn.Conn().Exec(ctx, `SET ROLE `+tenantRuntimeRole); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("activate tenant RLS runtime role: %w", err)
	}
	return &tenantScopedConn{Conn: conn, pgx: pgxConn, allowMaintenance: c.allowMaintenance}, nil
}

func (c tenantConnector) Driver() driver.Driver { return c.base.Driver() }

type tenantScopedConn struct {
	driver.Conn
	pgx              *stdlib.Conn
	allowMaintenance bool
	activeTenant     string
	tx               *tenantScopedTx
}

func (c *tenantScopedConn) applyTenant(ctx context.Context) error {
	if c.tx != nil {
		// 事务内的无作用域上下文沿用 BeginTx 的身份；显式切换租户或维护权限必须另开事务。
		_, tenantSpecified := ctx.Value(tenantContextKey{}).(string)
		maintenance, _ := ctx.Value(tenantMaintenanceContextKey{}).(bool)
		if (tenantSpecified || maintenance) && tenantSettingFromContext(ctx) != c.tx.setting {
			return errTenantTransactionScope
		}
		return nil
	}
	setting := tenantSettingFromContext(ctx)
	if setting == tenantMaintenanceSetting && !c.allowMaintenance {
		return errTenantMaintenancePool
	}
	return c.bindSessionTenant(ctx, setting)
}

func (c *tenantScopedConn) bindSessionTenant(ctx context.Context, setting string) error {
	// 缓存仅保存已成功写入的会话值。缺少显式租户的操作也必须和 unscoped 对比。
	if c.activeTenant == setting {
		return nil
	}
	c.activeTenant = ""
	if _, err := c.pgx.Conn().Exec(ctx, setTenantSessionSQL, setting); err != nil {
		return fmt.Errorf("bind session tenant RLS scope: %w", err)
	}
	c.activeTenant = setting
	return nil
}

func (c *tenantScopedConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *tenantScopedConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := c.applyTenant(ctx); err != nil {
		return nil, err
	}
	stmt, err := c.pgx.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return &tenantScopedStmt{Stmt: stmt, conn: c}, nil
}

func (c *tenantScopedConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *tenantScopedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if c.tx != nil {
		return nil, errors.New("tenant transaction is already active")
	}
	setting := tenantSettingFromContext(ctx)
	if setting == tenantMaintenanceSetting && !c.allowMaintenance {
		return nil, errTenantMaintenancePool
	}
	tx, err := c.pgx.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	// 不同的租户只绑定到当前事务，提交或回滚后数据库自动恢复会话值。
	if c.activeTenant != setting {
		if _, err = c.pgx.Conn().Exec(ctx, setTenantTransactionSQL, setting); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("bind transaction tenant RLS scope: %w", err)
		}
	}
	c.tx = &tenantScopedTx{Tx: tx, conn: c, setting: setting}
	return c.tx, nil
}

func (c *tenantScopedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.applyTenant(ctx); err != nil {
		return nil, err
	}
	return c.pgx.ExecContext(ctx, query, args)
}

func (c *tenantScopedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.applyTenant(ctx); err != nil {
		return nil, err
	}
	return c.pgx.QueryContext(ctx, query, args)
}

func (c *tenantScopedConn) Ping(ctx context.Context) error {
	if err := c.applyTenant(context.Background()); err != nil {
		return err
	}
	return c.pgx.Ping(ctx)
}

func (c *tenantScopedConn) CheckNamedValue(value *driver.NamedValue) error {
	return c.pgx.CheckNamedValue(value)
}

func (c *tenantScopedConn) ResetSession(ctx context.Context) error {
	// pgx 拒绝未结束事务。维护标记跨借用前必须清除，普通租户由下一条操作按需切换。
	if err := c.pgx.ResetSession(ctx); err != nil {
		return err
	}
	c.tx = nil
	if c.activeTenant == tenantMaintenanceSetting {
		if err := c.bindSessionTenant(ctx, tenantUnscopedSetting); err != nil {
			return driver.ErrBadConn
		}
	}
	return nil
}

type tenantScopedTx struct {
	driver.Tx
	conn    *tenantScopedConn
	setting string
}

func (t *tenantScopedTx) Commit() error {
	defer t.clearScope()
	return t.Tx.Commit()
}

func (t *tenantScopedTx) Rollback() error {
	defer t.clearScope()
	return t.Tx.Rollback()
}

func (t *tenantScopedTx) clearScope() {
	// 提交失败也必须移除 Go 侧的事务身份。下一次操作只使用自己的上下文和会话值。
	if t.conn.tx == t {
		t.conn.tx = nil
	}
}

type tenantScopedStmt struct {
	driver.Stmt
	conn *tenantScopedConn
}

func (s *tenantScopedStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if err := s.conn.applyTenant(ctx); err != nil {
		return nil, err
	}
	return s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
}

func (s *tenantScopedStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if err := s.conn.applyTenant(ctx); err != nil {
		return nil, err
	}
	return s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
}

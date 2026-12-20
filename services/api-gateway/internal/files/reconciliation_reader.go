package files

import (
	"context"
	"database/sql"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

type reconciliationReadQueries interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type maintenanceReconciliationReader struct{ pool *sql.DB }

// NewMaintenanceReconciliationReader 供已授权的平台巡检状态入口使用，依赖独立维护连接池。
func NewMaintenanceReconciliationReader(pool *sql.DB) ReconciliationReader {
	if pool == nil {
		return nil
	}
	return &maintenanceReconciliationReader{pool: pool}
}

func (r *maintenanceReconciliationReader) LatestReconciliation(ctx context.Context) (ReconciliationRun, []ReconciliationFinding, error) {
	// 平台管理员的登录租户只用于请求授权。按整轮读取时也须包括其他租户和无归属的孤立对象。
	ctx = db.WithTenantMaintenance(db.WithTenant(ctx, ""))
	// 运行和发现项共用只读快照，以免读到巡检提交前后的两份状态。
	tx, err := r.pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return ReconciliationRun{}, nil, err
	}
	defer tx.Rollback()
	run, findings, err := latestReconciliation(ctx, tx)
	if err != nil {
		return run, nil, err
	}
	if err := tx.Commit(); err != nil {
		return run, nil, err
	}
	return run, findings, nil
}

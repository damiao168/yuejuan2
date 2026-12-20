package db

import (
	"context"
	"errors"
	"testing"
)

func TestTenantTransactionScopeRejectsExplicitChanges(t *testing.T) {
	tests := []struct {
		name    string
		pinned  string
		ctx     context.Context
		wantErr bool
	}{
		{"tenant inherits default", "tenant-a", context.Background(), false},
		{"tenant accepts same", "tenant-a", WithTenant(context.Background(), "tenant-a"), false},
		{"tenant rejects other", "tenant-a", WithTenant(context.Background(), "tenant-b"), true},
		{"tenant rejects empty", "tenant-a", WithTenant(context.Background(), ""), true},
		{"tenant rejects maintenance", "tenant-a", WithTenantMaintenance(context.Background()), true},
		{"maintenance inherits default", tenantMaintenanceSetting, context.Background(), false},
		{"maintenance accepts same", tenantMaintenanceSetting, WithTenantMaintenance(context.Background()), false},
		{"maintenance rejects tenant", tenantMaintenanceSetting, WithTenant(context.Background(), "tenant-a"), true},
		{"unscoped inherits default", tenantUnscopedSetting, context.Background(), false},
		{"unscoped rejects tenant", tenantUnscopedSetting, WithTenant(context.Background(), "tenant-a"), true},
		{"unscoped rejects maintenance", tenantUnscopedSetting, WithTenantMaintenance(context.Background()), true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// 不配置底层连接；事务内验证不应再访问数据库设置角色或租户。
			conn := &tenantScopedConn{tx: &tenantScopedTx{setting: test.pinned}}
			err := conn.applyTenant(test.ctx)
			if !errors.Is(err, errTenantTransactionScope) && err != nil {
				t.Fatalf("unexpected scope error: %v", err)
			}
			if (err != nil) != test.wantErr {
				t.Fatalf("scope error=%v, wantErr=%t", err, test.wantErr)
			}
		})
	}
}

type failingTenantTx struct{ err error }

func (t failingTenantTx) Commit() error   { return t.err }
func (t failingTenantTx) Rollback() error { return t.err }

func TestTenantTransactionFinishClearsScopeEvenWhenDriverFails(t *testing.T) {
	finishErr := errors.New("connection closed")
	for _, commit := range []bool{true, false} {
		conn := &tenantScopedConn{}
		tx := &tenantScopedTx{Tx: failingTenantTx{finishErr}, conn: conn, setting: "tenant-a"}
		conn.tx = tx
		var err error
		if commit {
			err = tx.Commit()
		} else {
			err = tx.Rollback()
		}
		if !errors.Is(err, finishErr) || conn.tx != nil {
			t.Fatalf("commit=%t: finish error=%v, pinned transaction=%v", commit, err, conn.tx)
		}
	}
}

package server

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	database "edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

// 绑定尚未写入时使用合法的考试、模板和操作者测试 INSERT，避免唯一键冲突掩盖 WITH CHECK 的拒绝。
func e2eAssertTemplateBindingRLSRejectedInserts(t *testing.T, runtimeDB *sql.DB, fixture story056AcceptanceFixture) {
	t.Helper()
	for _, scope := range []struct {
		name string
		ctx  context.Context
	}{
		{"unscoped", context.Background()},
		{"other tenant", database.WithTenant(context.Background(), uuid.NewString())},
	} {
		for _, statement := range []struct {
			table string
			sql   string
			args  []any
		}{
			{
				"exam_answer_sheet_template_binding",
				`INSERT INTO exam_answer_sheet_template_binding (tenant_id,exam_id,template_id,template_content_hash,bound_by) VALUES ($1::uuid,$2::uuid,$3::uuid,$4,$5::uuid)`,
				[]any{fixture.TenantID, fixture.ExamID, fixture.TemplateID, fixture.TemplateContentHash, fixture.AdminID},
			},
			{
				"exam_answer_sheet_template_binding_revision",
				`INSERT INTO exam_answer_sheet_template_binding_revision (tenant_id,exam_id,last_revision) VALUES ($1::uuid,$2::uuid,0)`,
				[]any{fixture.TenantID, fixture.ExamID},
			},
		} {
			_, err := runtimeDB.ExecContext(scope.ctx, statement.sql, statement.args...)
			e2eRequireTemplateBindingRLSWriteDenied(t, err, scope.name+" insert "+statement.table)
		}
	}
}

// 以受限连接查询真实目录和现存行，同时覆盖读过滤、写过滤和租户字段变更；HTTP 流程另验证本租户绑定、解绑和游标递增。
func e2eAssertTemplateBindingTenantRLS(t *testing.T, runtimeDB, maintenanceDB *sql.DB, fixture story056AcceptanceFixture) {
	t.Helper()
	var runtimeRole string
	var privileged bool
	if err := runtimeDB.QueryRow(`SELECT current_user,rolsuper OR rolbypassrls FROM pg_roles WHERE rolname=SESSION_USER`).Scan(&runtimeRole, &privileged); err != nil || privileged || runtimeRole != "edugrade_tenant_runtime" {
		t.Fatalf("binding RLS requires a restricted runtime identity: role=%q privileged=%t err=%v", runtimeRole, privileged, err)
	}
	for _, table := range []string{"exam_answer_sheet_template_binding", "exam_answer_sheet_template_binding_revision"} {
		var enabled, forced, hasReadAndWritePolicy bool
		if err := runtimeDB.QueryRow(`SELECT c.relrowsecurity,c.relforcerowsecurity,
EXISTS(SELECT 1 FROM pg_policy p WHERE p.polrelid=c.oid AND p.polcmd='*' AND p.polqual IS NOT NULL AND p.polwithcheck IS NOT NULL)
FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relname=$1`, table).Scan(&enabled, &forced, &hasReadAndWritePolicy); err != nil || !enabled || !forced || !hasReadAndWritePolicy {
			t.Fatalf("binding RLS is incomplete: table=%s enabled=%t forced=%t policy=%t err=%v", table, enabled, forced, hasReadAndWritePolicy, err)
		}
		for _, scope := range []struct {
			name string
			pool *sql.DB
			ctx  context.Context
			want int
		}{
			{"unscoped", runtimeDB, context.Background(), 0},
			{"other tenant", runtimeDB, database.WithTenant(context.Background(), uuid.NewString()), 0},
			{"own tenant", runtimeDB, database.WithTenant(context.Background(), fixture.TenantID), 1},
			{"maintenance", maintenanceDB, database.WithTenantMaintenance(context.Background()), 1},
			{"maintenance pool reset", maintenanceDB, context.Background(), 0},
		} {
			var count int
			if err := scope.pool.QueryRowContext(scope.ctx, `SELECT count(*) FROM `+table+` WHERE exam_id=$1::uuid`, fixture.ExamID).Scan(&count); err != nil || count != scope.want {
				t.Fatalf("%s must see %d %s rows: count=%d err=%v", scope.name, scope.want, table, count, err)
			}
			if scope.want != 0 {
				continue
			}
			for _, statement := range []string{`UPDATE ` + table + ` SET updated_at=updated_at WHERE exam_id=$1::uuid`, `DELETE FROM ` + table + ` WHERE exam_id=$1::uuid`} {
				result, err := scope.pool.ExecContext(scope.ctx, statement, fixture.ExamID)
				if err != nil {
					t.Fatalf("%s write must filter foreign %s rows: %v", scope.name, table, err)
				}
				if affected, err := result.RowsAffected(); err != nil || affected != 0 {
					t.Fatalf("%s changed foreign %s rows: affected=%d err=%v", scope.name, table, affected, err)
				}
			}
		}
		_, err := runtimeDB.ExecContext(database.WithTenant(context.Background(), fixture.TenantID), `UPDATE `+table+` SET tenant_id=$2::uuid WHERE exam_id=$1::uuid`, fixture.ExamID, uuid.NewString())
		e2eRequireTemplateBindingRLSWriteDenied(t, err, "move "+table+" to another tenant")
	}
}

func e2eRequireTemplateBindingRLSWriteDenied(t *testing.T, err error, operation string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("%s must fail with insufficient_privilege: %v", operation, err)
	}
}

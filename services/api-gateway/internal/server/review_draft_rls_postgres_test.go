package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	database "edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestReviewDraftTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for the review draft RLS upgrade")
	}
	adminDB := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrationsThrough(t, adminDB, "000239_review_annotation_tenant_rls.sql")
	e2eActivatePostgresDemoUsers(t, adminDB, []string{"grader", "teacher"})
	f := seedBookmarkPostgresFixture(t, adminDB)
	ctx := t.Context()

	// 先写入一条未提交草稿，再升级到强制 RLS；同时保留空任务验证升级后的首次保存。
	var historicalID, newTaskID string
	if err := adminDB.QueryRowContext(ctx, `
INSERT INTO review_draft (tenant_id,review_task_id,reviewer_id,score,private_note)
VALUES ($1,$2,$3,2,'synthetic historical private note') RETURNING id::text
`, f.tenant, f.task, f.grader).Scan(&historicalID); err != nil {
		t.Fatal(err)
	}
	if err := adminDB.QueryRowContext(ctx, `
INSERT INTO review_task (
  tenant_id,exam_id,question_id,question_no,answer_segment_id,submission_id,anonymous_code,
  source,status,assigned_to,created_by
)
SELECT tenant_id,exam_id,question_id,question_no,answer_segment_id,submission_id,anonymous_code,
       'score_anomaly','assigned',assigned_to,created_by
FROM review_task WHERE tenant_id=$1 AND id=$2
RETURNING id::text
`, f.tenant, f.task).Scan(&newTaskID); err != nil {
		t.Fatal(err)
	}
	e2eApplyPostgresMigrations(t, adminDB)

	runtimeDB := panelRoleRLSPostgresDB(t, adminDB, dsn)
	maintenanceDB := maintenanceRLSFixturePool(t, adminDB, dsn)
	assertReviewDraftTenantScopes(t, runtimeDB, maintenanceDB, f, historicalID)
	router := e2ePostgresRouter(runtimeDB)
	graderToken := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	path := "/api/v1/review-tasks/" + f.task + "/draft"
	loaded := e2eGetJSON(t, router, path, graderToken, http.StatusOK)["draft"].(map[string]any)
	if loaded["id"] != historicalID || loaded["private_note"] != "synthetic historical private note" || loaded["revision"] != float64(1) {
		t.Fatalf("historical draft was not preserved: %#v", loaded)
	}

	edit := `{"score":3,"rubric_selections":[],"private_note":"synthetic updated private note","expected_revision":1}`
	saved := e2ePostJSON(t, router, http.MethodPut, path, graderToken, edit, http.StatusOK)["draft"].(map[string]any)
	if saved["id"] != historicalID || saved["private_note"] != "synthetic updated private note" || saved["revision"] != float64(2) {
		t.Fatalf("reviewer did not update the existing draft: %#v", saved)
	}
	e2eExpectStatus(t, router, http.MethodPut, path, graderToken, edit, http.StatusConflict)

	// 同租户角色的分派授权仍须由应用检查。缺少分派的账户不能读取其他教师的草稿。
	teacherToken := e2eLoginWithTenant(t, router, "demo", "teacher", "ChangeMe123!")
	e2eExpectStatus(t, router, http.MethodGet, path, teacherToken, "", http.StatusForbidden)
	newPath := "/api/v1/review-tasks/" + newTaskID + "/draft"
	fresh := e2ePostJSON(t, router, http.MethodPut, newPath, graderToken,
		`{"score":1,"rubric_selections":[],"private_note":"synthetic new draft","expected_revision":0}`, http.StatusOK)["draft"].(map[string]any)
	if fresh["id"] == historicalID || fresh["private_note"] != "synthetic new draft" || fresh["revision"] != float64(1) {
		t.Fatalf("first save did not create a separate draft: %#v", fresh)
	}
}

func assertReviewDraftTenantScopes(t *testing.T, runtimeDB, maintenanceDB *sql.DB, f bookmarkPostgresFixture, id string) {
	t.Helper()
	ctx := t.Context()
	var enabled, forced bool
	if err := runtimeDB.QueryRowContext(ctx, `SELECT relrowsecurity,relforcerowsecurity FROM pg_class WHERE oid='public.review_draft'::regclass`).Scan(&enabled, &forced); err != nil || !enabled || !forced {
		t.Fatalf("review_draft requires forced RLS: enabled=%t forced=%t err=%v", enabled, forced, err)
	}
	// 分别在业务池和维护池复用连接，验证解除作用域后不会留下读取权限。
	for _, scope := range []struct {
		name string
		pool *sql.DB
		ctx  context.Context
		want int
	}{
		{"own tenant", runtimeDB, database.WithTenant(ctx, f.tenant), 1},
		{"unscoped", runtimeDB, ctx, 0},
		{"maintenance", maintenanceDB, database.WithTenantMaintenance(ctx), 1},
		{"maintenance pool reset", maintenanceDB, ctx, 0},
		{"platform tenant", runtimeDB, database.WithTenant(ctx, auth.PlatformTenantID), 0},
	} {
		var count int
		if err := scope.pool.QueryRowContext(scope.ctx, `SELECT count(*) FROM review_draft WHERE id=$1`, id).Scan(&count); err != nil || count != scope.want {
			t.Fatalf("%s review draft count=%d want=%d err=%v", scope.name, count, scope.want, err)
		}
		if scope.want != 0 {
			continue
		}
		for _, query := range []string{
			`UPDATE review_draft SET private_note=private_note WHERE id=$1`,
			`DELETE FROM review_draft WHERE id=$1`,
		} {
			result, err := scope.pool.ExecContext(scope.ctx, query, id)
			if err != nil {
				t.Fatalf("%s review draft mutation: %v", scope.name, err)
			}
			if affected, err := result.RowsAffected(); err != nil || affected != 0 {
				t.Fatalf("%s review draft mutation: affected=%d err=%v", scope.name, affected, err)
			}
		}
		// 使用同租户下有效的另一教师外键，避免唯一约束掩盖 INSERT 的 RLS 写检查。
		_, err := scope.pool.ExecContext(scope.ctx,
			`INSERT INTO review_draft (tenant_id,review_task_id,reviewer_id) VALUES ($1,$2,$3)`, f.tenant, f.task, f.other)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("%s review draft insert must be denied by row policy: %v", scope.name, err)
		}
	}
}

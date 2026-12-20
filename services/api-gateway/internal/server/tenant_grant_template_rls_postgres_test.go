package server

import (
	"errors"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/org"
)

func TestTenantGrantTemplateIsolationWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	owner := e2eOpenMigratedPostgresTestDB(t, dsn)
	runtime := panelRoleRLSPostgresDB(t, owner, dsn)
	store := org.NewPostgresStore(runtime)
	ctx := db.WithTenant(t.Context(), auth.PlatformTenantID)
	input := org.TenantProvision{Name: "Synthetic authorization school", Code: "template-first",
		AdminUsername: "first_manager", AdminDisplayName: "Synthetic manager", PasswordHash: "unused"}

	// 即使主库中有完整模板，未认证连接也不能复制。已绑定的学校更不能冒充平台。
	if _, err := store.CreateTenant(t.Context(), input); err == nil {
		t.Fatal("unscoped provisioning unexpectedly succeeded")
	}
	created, err := store.CreateTenant(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	school := db.WithTenant(t.Context(), created.ID)
	input.Code = "template-rollback"
	if _, err := store.CreateTenant(school, input); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("school must not provision a tenant: %v", err)
	}

	// 使用同一条受限连接切回新学校。除新主键外，逐项核对角色、权限和绑定关系。
	var visible, foreign int
	if err := runtime.QueryRowContext(school, `
SELECT count(*), count(*) FILTER (WHERE tenant_id<>$1 OR code='platform_admin') FROM role`, created.ID).Scan(&visible, &foreign); err != nil || visible != 10 || foreign != 0 {
		t.Fatalf("school role inventory: visible=%d foreign=%d err=%v", visible, foreign, err)
	}
	var missing int
	if err := owner.QueryRowContext(t.Context(), `
WITH matrix AS (
  SELECT r.tenant_id, r.code, r.name, r.scope_type, r.description,
         COALESCE(array_agg(p.code ORDER BY p.code) FILTER (WHERE p.id IS NOT NULL), '{}') AS permissions
  FROM role r
  LEFT JOIN role_permission rp ON rp.tenant_id=r.tenant_id AND rp.role_id=r.id AND rp.deleted_at IS NULL
  LEFT JOIN permission p ON p.tenant_id=r.tenant_id AND p.id=rp.permission_id AND p.deleted_at IS NULL
  WHERE r.tenant_id IN ($1,$2) AND r.deleted_at IS NULL
    AND (r.tenant_id=$2 OR r.code IN ('tenant_admin','school_admin','teacher','grader','auditor',
        'arbitrator','student','page_processing_worker','ocr_worker','image_quality_worker'))
  GROUP BY r.id
), expected AS (SELECT * FROM matrix WHERE tenant_id=$1),
   actual AS (SELECT * FROM matrix WHERE tenant_id=$2)
SELECT count(*) FROM expected e FULL JOIN actual a USING(code)
WHERE (e.name,e.scope_type,e.description,e.permissions) IS DISTINCT FROM (a.name,a.scope_type,a.description,a.permissions)`,
		auth.PlatformTenantID, created.ID).Scan(&missing); err != nil || missing != 0 {
		t.Fatalf("provisioned matrix differs in %d roles: %v", missing, err)
	}

	// 模拟绑定写入被触发器静默丢弃。即便 SQL 没有报错，也不能提交残缺的学校。
	bookmarkExec(t, owner, `CREATE FUNCTION omit_assignment() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RETURN NULL; END $$`)
	bookmarkExec(t, owner, `CREATE TRIGGER omit_assignment BEFORE INSERT ON role_permission
FOR EACH ROW EXECUTE FUNCTION omit_assignment()`)
	if _, err := store.CreateTenant(ctx, input); err == nil || !strings.Contains(err.Error(), "incomplete school grant template") {
		t.Fatalf("missing binding must abort provisioning: %v", err)
	}
	var count int
	if err := owner.QueryRowContext(t.Context(), "SELECT count(*) FROM tenant WHERE code=$1", input.Code).Scan(&count); err != nil || count != 0 {
		t.Fatalf("incomplete tenant was committed: count=%d err=%v", count, err)
	}
	bookmarkExec(t, owner, "DROP TRIGGER omit_assignment ON role_permission")
	if _, err := store.CreateTenant(ctx, input); err != nil {
		t.Fatalf("retry must succeed with the original school code: %v", err)
	}
}

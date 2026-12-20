package server

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

func TestStory060ProvisioningWithPostgresIsScopedAndIdempotent(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is not set; skipping STORY-060 provisioning PostgreSQL regression test")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)

	store := auth.NewPostgresStore(db)
	assertStory060SchoolAdminProvision(t, t.Context(), db, store)
}

// 第二次开通更新同一用户和角色关系，浏览器夹具始终只持有学校权限。
func assertStory060SchoolAdminProvision(t *testing.T, ctx context.Context, db *sql.DB, store *auth.PostgresStore) {
	t.Helper()
	const username = "story060_provision_school_admin_test"
	const displayV2 = "STORY-060 School Admin V2"
	if err := store.ProvisionStory060SchoolAdmin(ctx, username, "STORY-060 School Admin V1", "hash-v1"); err != nil {
		t.Fatalf("first provisioning: %v", err)
	}
	if err := store.ProvisionStory060SchoolAdmin(ctx, username, displayV2, "hash-v2"); err != nil {
		t.Fatalf("idempotent provisioning: %v", err)
	}

	var userCount, assignmentCount int
	var displayName, passwordHash, roleCode, scope string
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*), max(display_name), max(password_hash)
FROM app_user
WHERE tenant_id = '00000000-0000-0000-0000-000000000001'::uuid
  AND username = $1
  AND status = 'active'
  AND deleted_at IS NULL
`, username).Scan(&userCount, &displayName, &passwordHash); err != nil {
		t.Fatalf("query provisioned user: %v", err)
	}
	if userCount != 1 || displayName != displayV2 || passwordHash != "hash-v2" {
		t.Fatalf("provisioned user was not updated idempotently: count=%d display=%q hash=%q", userCount, displayName, passwordHash)
	}

	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*), max(role.code), max(assignment.data_scope->>'scope')
FROM user_role assignment
JOIN app_user user_account
  ON user_account.tenant_id = assignment.tenant_id
 AND user_account.id = assignment.user_id
JOIN role
  ON role.tenant_id = assignment.tenant_id
 AND role.id = assignment.role_id
WHERE assignment.tenant_id = '00000000-0000-0000-0000-000000000001'::uuid
  AND user_account.username = $1
  AND assignment.deleted_at IS NULL
`, username).Scan(&assignmentCount, &roleCode, &scope); err != nil {
		t.Fatalf("query provisioned role assignment: %v", err)
	}
	if assignmentCount != 1 || roleCode != "school_admin" || scope != "school" {
		t.Fatalf("unexpected school-admin assignment: count=%d role=%q scope=%q", assignmentCount, roleCode, scope)
	}
}

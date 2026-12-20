package auth_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// TestAuthorizationContractPostgres 检查最终数据库状态，包括后续迁移撤销或修复的授权；不从 SQL 源文本推断授权结果。
func TestAuthorizationContractPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for PostgreSQL authorization contract test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	adminConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse PostgreSQL DSN: %v", err)
	}
	adminConfig.Database = "postgres"
	admin, err := pgx.ConnectConfig(ctx, adminConfig)
	if err != nil {
		t.Fatalf("connect to PostgreSQL administration database: %v", err)
	}
	defer admin.Close(context.Background())

	databaseName := "edugrade_auth_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quotedName := pgx.Identifier{databaseName}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quotedName); err != nil {
		t.Fatalf("create isolated authorization database: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		cleanupAdmin, err := pgx.ConnectConfig(cleanupCtx, adminConfig)
		if err != nil {
			t.Errorf("connect to clean up authorization database: %v", err)
			return
		}
		defer cleanupAdmin.Close(context.Background())
		if _, err := cleanupAdmin.Exec(cleanupCtx, "DROP DATABASE "+quotedName+" WITH (FORCE)"); err != nil {
			t.Errorf("drop isolated authorization database: %v", err)
		}
	})

	testConfig := adminConfig.Copy()
	testConfig.Database = databaseName
	testConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	db, err := pgx.ConnectConfig(ctx, testConfig)
	if err != nil {
		t.Fatalf("connect to isolated authorization database: %v", err)
	}
	defer db.Close(context.Background())

	applyAuthorizationContractMigrations(t, ctx, db)
	assertWorkerRoleSplitBackfill(t, ctx, db)

	contractRaw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "authorization", "role-matrix.json"))
	if err != nil {
		t.Fatalf("read authorization contract: %v", err)
	}
	contract := map[string]authorizationRoleContract{}
	if err := json.Unmarshal(contractRaw, &contract); err != nil {
		t.Fatalf("decode authorization contract: %v", err)
	}
	for _, tenantCode := range []string{"platform", "demo"} {
		actual := readAuthorizationMatrix(t, ctx, db, tenantCode)
		if differences := compareAuthorizationMatrix(contract, actual); len(differences) > 0 {
			t.Errorf("%s tenant RBAC differs from role-matrix.json:\n%s", tenantCode, strings.Join(differences, "\n"))
		}
	}
}

type databaseRoleContract struct {
	Scope       string
	Permissions []string
}

func readAuthorizationMatrix(t *testing.T, ctx context.Context, db *pgx.Conn, tenantCode string) map[string]databaseRoleContract {
	t.Helper()
	rows, err := db.Query(ctx, `
SELECT r.code, r.scope_type, COALESCE(array_agg(p.code ORDER BY p.code)
  FILTER (WHERE p.code IS NOT NULL), ARRAY[]::text[])
FROM tenant t
JOIN role r ON r.tenant_id=t.id AND r.deleted_at IS NULL
LEFT JOIN role_permission rp ON rp.tenant_id=r.tenant_id AND rp.role_id=r.id AND rp.deleted_at IS NULL
LEFT JOIN permission p ON p.tenant_id=rp.tenant_id AND p.id=rp.permission_id AND p.deleted_at IS NULL
WHERE t.code=$1 AND t.deleted_at IS NULL
GROUP BY r.code, r.scope_type`, tenantCode)
	if err != nil {
		t.Fatalf("read %s RBAC matrix: %v", tenantCode, err)
	}
	defer rows.Close()
	actual := map[string]databaseRoleContract{}
	for rows.Next() {
		var code string
		var role databaseRoleContract
		if err := rows.Scan(&code, &role.Scope, &role.Permissions); err != nil {
			t.Fatalf("scan %s RBAC matrix: %v", tenantCode, err)
		}
		actual[code] = role
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %s RBAC matrix: %v", tenantCode, err)
	}
	if len(actual) == 0 {
		t.Fatalf("%s has no active roles after migrations", tenantCode)
	}
	return actual
}

func compareAuthorizationMatrix(contract map[string]authorizationRoleContract, actual map[string]databaseRoleContract) []string {
	differences := []string{}
	for code, expected := range contract {
		role, ok := actual[code]
		if !ok {
			differences = append(differences, fmt.Sprintf("missing database role %s", code))
			continue
		}
		differences = append(differences, authorizationRoleDifferences(code, expected, role)...)
	}
	for code := range actual {
		if _, ok := contract[code]; !ok {
			differences = append(differences, fmt.Sprintf("undocumented database role %s", code))
		}
	}
	slices.Sort(differences)
	return differences
}

func TestCompareAuthorizationMatrixDetectsBothDirections(t *testing.T) {
	contract := map[string]authorizationRoleContract{
		"worker": {Scope: "service", Permissions: []string{"orchestrator:manage"}},
	}
	actual := map[string]databaseRoleContract{
		"worker": {Scope: "tenant", Permissions: []string{"file:manage"}},
		"extra":  {Scope: "tenant"},
	}
	differences := strings.Join(compareAuthorizationMatrix(contract, actual), "\n")
	for _, expected := range []string{"worker scope", "worker missing database grant", "worker has undocumented database grant", "undocumented database role extra"} {
		if !strings.Contains(differences, expected) {
			t.Fatalf("missing %q from differences: %s", expected, differences)
		}
	}
}

// 按历史文件顺序完整执行迁移，再读取隔离数据库的最终授权矩阵。
func applyAuthorizationContractMigrations(t *testing.T, ctx context.Context, db *pgx.Conn) {
	t.Helper()
	migrationFiles, err := filepath.Glob(filepath.Join("..", "..", "migrations", "*.sql"))
	if err != nil || len(migrationFiles) == 0 {
		t.Fatalf("find migrations: %v (count=%d)", err, len(migrationFiles))
	}
	slices.Sort(migrationFiles)
	for _, file := range migrationFiles {
		if filepath.Base(file) == "000234_split_worker_service_roles.sql" {
			seedWorkerRoleSplitBackfill(t, ctx, db)
		}
		sqlText, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read migration %s: %v", file, err)
		}
		if _, err := db.Exec(ctx, string(sqlText)); err != nil {
			t.Fatalf("apply migration %s: %v", filepath.Base(file), err)
		}
	}
}

// 升级前的账号全用旧处理角色。默认平台账号可自动识别，自定义账号和学校账号继续沿用旧角色。
func seedWorkerRoleSplitBackfill(t *testing.T, ctx context.Context, db *pgx.Conn) {
	t.Helper()
	if _, err := db.Exec(ctx, `
WITH accounts AS (
  INSERT INTO app_user (tenant_id, username, display_name, password_hash, status)
  SELECT t.id, fixture.username, fixture.username, 'fixture-only', 'active'
  FROM tenant t
  JOIN (VALUES ('platform','ocr_worker'), ('platform','image_quality_worker'),
               ('platform','custom_ocr_fixture'), ('demo','ocr_worker')) fixture(tenant_code, username)
    ON fixture.tenant_code = t.code
  RETURNING id, tenant_id
)
INSERT INTO user_role (tenant_id, user_id, role_id, data_scope)
SELECT a.tenant_id, a.id, r.id, '{"scope":"service"}'::jsonb
FROM accounts a JOIN role r ON r.tenant_id = a.tenant_id AND r.code = 'page_processing_worker'
`); err != nil {
		t.Fatalf("seed legacy worker accounts: %v", err)
	}
}

func assertWorkerRoleSplitBackfill(t *testing.T, ctx context.Context, db *pgx.Conn) {
	t.Helper()
	for _, tc := range []struct {
		tenant, username, role string
		epoch                  int
	}{
		{"platform", "ocr_worker", "ocr_worker", 2},
		{"platform", "image_quality_worker", "image_quality_worker", 2},
		{"platform", "custom_ocr_fixture", "page_processing_worker", 1},
		{"demo", "ocr_worker", "page_processing_worker", 1},
	} {
		var roles []string
		var epoch int
		err := db.QueryRow(ctx, `
SELECT array_agg(r.code), u.security_epoch
FROM app_user u
JOIN tenant t ON t.id = u.tenant_id
JOIN user_role ur ON ur.tenant_id = u.tenant_id AND ur.user_id = u.id AND ur.deleted_at IS NULL
JOIN role r ON r.tenant_id = ur.tenant_id AND r.id = ur.role_id AND r.deleted_at IS NULL
WHERE t.code = $1 AND u.username = $2
GROUP BY u.security_epoch
`, tc.tenant, tc.username).Scan(&roles, &epoch)
		if err != nil || !slices.Equal(roles, []string{tc.role}) || epoch != tc.epoch {
			t.Errorf("%s/%s roles=%v epoch=%d, want [%s] epoch=%d: %v", tc.tenant, tc.username, roles, epoch, tc.role, tc.epoch, err)
		}
	}
}

// 同一角色同时核对范围、缺失权限和额外权限；调用方统一排序全部差异。
func authorizationRoleDifferences(code string, expected authorizationRoleContract, role databaseRoleContract) []string {
	differences := []string{}
	if role.Scope != expected.Scope {
		differences = append(differences, fmt.Sprintf("%s scope: contract=%s database=%s", code, expected.Scope, role.Scope))
	}
	want := append([]string(nil), expected.Permissions...)
	slices.Sort(want)
	for _, permission := range want {
		if !slices.Contains(role.Permissions, permission) {
			differences = append(differences, fmt.Sprintf("%s missing database grant %s", code, permission))
		}
	}
	for _, permission := range role.Permissions {
		if !slices.Contains(want, permission) {
			differences = append(differences, fmt.Sprintf("%s has undocumented database grant %s", code, permission))
		}
	}
	return differences
}

package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func managedSchoolPostgresFixture(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	if dsn := strings.TrimSpace(os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL")); dsn != "" {
		return authScopePostgresFixtureDSN(t, dsn)
	}
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL or YUEJUAN_BINDING_TEST_DATABASE_URL is required for PostgreSQL account management regression")
	}
	return authScopePostgresFixtureConfig(t, migratedAuthPostgresConfig(t, dsn))
}

// 登录测试需要完整 public 表上的策略和触发器。仅使用新建的随机库，避免改动共享夹具。
func migratedAuthPostgresConfig(t *testing.T, dsn string) *pgx.ConnConfig {
	t.Helper()
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.Database = "postgres"
	admin := stdlib.OpenDB(*config)
	databaseName := "auth_management_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quotedName := pgx.Identifier{databaseName}.Sanitize()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+quotedName); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, done := context.WithTimeout(context.Background(), 15*time.Second)
		defer done()
		if _, err := admin.ExecContext(cleanupCtx, "DROP DATABASE "+quotedName+" WITH (FORCE)"); err != nil {
			t.Errorf("remove isolated account management database: %v", err)
		}
		admin.Close()
	})
	ownerConfig := config.Copy()
	ownerConfig.Database = databaseName
	owner := stdlib.OpenDB(*ownerConfig)
	defer owner.Close()
	paths, err := filepath.Glob(filepath.Join("..", "..", "migrations", "*.sql"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("find account management migrations: %v (count=%d)", err, len(paths))
	}
	slices.Sort(paths)
	// 每个历史迁移单独提交，保持正式迁移的锁与审计时间边界；只写入本次随机隔离库。
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := owner.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, string(raw)); err != nil {
			tx.Rollback()
			t.Fatalf("migration %s: %v", filepath.Base(path), err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	return ownerConfig
}

func TestPostgresManagedUserMutationsRequireManagedSchoolForMixedRoleActor(t *testing.T) {
	ctx, db := managedSchoolPostgresFixture(t)
	for _, table := range []string{"tenant", "school", "auth_activation", "auth_recovery"} {
		execAuthScopeFixture(t, ctx, db, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING INDEXES)")
	}
	tenant, foreignTenant, schoolA, schoolB, classB := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	actor := User{ID: uuid.NewString(), TenantID: tenant, TenantCode: "synthetic", Roles: []string{"school_admin", "teacher"}, DataScope: map[string]any{
		"school_admin": map[string]any{"scope": "school"},
		"teacher":      map[string]any{"scope": "class"},
	}}
	execAuthScopeFixture(t, ctx, db, `INSERT INTO tenant(id,tenant_id,name,code,status) VALUES($1,$1,'Synthetic tenant','synthetic','active')`, tenant)
	for _, school := range []string{schoolA, schoolB} {
		execAuthScopeFixture(t, ctx, db, `INSERT INTO school(id,tenant_id,name,code,status) VALUES($1::uuid,$2,'Synthetic school',$1::text,'active')`, school, tenant)
	}
	execAuthScopeFixture(t, ctx, db, `INSERT INTO app_user(id,tenant_id,school_id,username,display_name,password_hash,status) VALUES($1,$2,$3,'synthetic-manager','Synthetic manager','unused','active')`, actor.ID, tenant, schoolA)
	execAuthScopeFixture(t, ctx, db, `INSERT INTO school_class(id,tenant_id,school_id,grade_id,academic_year_id,grade_cohort_id,name,code,status) VALUES($1,$2,$3,$4,$5,$6,'Synthetic class','synthetic','active')`, classB, tenant, schoolB, uuid.NewString(), uuid.NewString(), uuid.NewString())
	execAuthScopeFixture(t, ctx, db, `INSERT INTO teacher_class(tenant_id,teacher_id,class_id) VALUES($1,$2,$3)`, tenant, actor.ID, classB)
	roles := map[string]string{"teacher": uuid.NewString(), "grader": uuid.NewString()}
	for code, id := range roles {
		execAuthScopeFixture(t, ctx, db, `INSERT INTO role(id,tenant_id,code,name,scope_type) VALUES($1,$2,$3,$3,$4)`, id, tenant, code, RolePolicy(code).CanonicalScope)
	}
	store := NewPostgresStore(db)
	// 可分配角色在同租户内按代码解析；外租户的一条有效角色也不能补齐本租户缺失的角色。
	execAuthScopeFixture(t, ctx, db, `INSERT INTO role(tenant_id,code,name,scope_type) VALUES($1,'arbitrator','Foreign arbitrator','exam_task')`, foreignTenant)
	execAuthScopeFixture(t, ctx, db, `INSERT INTO app_user(tenant_id,username,display_name,password_hash,status) VALUES($1,'synthetic-foreign','Foreign account','unused','active')`, foreignTenant)
	users, err := store.ListManagedUsers(ctx, tenant, ManagedUserFilter{Query: "synthetic"})
	if err != nil || len(users) != 1 || users[0].ID != actor.ID {
		t.Fatalf("tenant account listing exposed or omitted accounts: %+v, %v", users, err)
	}
	scope, err := store.ResolveAccessScope(ctx, actor)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.CreateManagedUser(ctx, actor, scope, CreateManagedUserInput{
		Username: "new-arbitrator", DisplayName: "Synthetic arbitrator", RoleCode: "arbitrator", SchoolID: schoolA, TeachingSubjects: []string{"mathematics"},
	}, "unused")
	if !errors.Is(err, ErrRoleNotFound) {
		t.Fatalf("creation with a foreign-only role returned %v", err)
	}
	// 几百条历史角色优先排序，仍不能截断当前校管可分配的有限角色集合。
	execAuthScopeFixture(t, ctx, db, `
INSERT INTO role(tenant_id,code,name,scope_type)
SELECT $1, 'historical-'||n, '0 invalid role '||n, 'exam_task' FROM generate_series(1,550) n
`, tenant)
	execAuthScopeFixture(t, ctx, db, `
INSERT INTO role(tenant_id,code,name,scope_type) VALUES
  ($1,'arbitrator','0 wrong scope','tenant'),
  ($1,'auditor','0 tenant role','tenant'),
  ($1,'school_admin','0 school management','school')
`, tenant)
	assignable, err := store.ListAssignableRoles(ctx, actor)
	if err != nil || len(assignable) != 2 || assignable[0].Code != "grader" || assignable[1].Code != "teacher" {
		t.Fatalf("role listing must filter actor policy before the limit: %+v, %v", assignable, err)
	}
	// 历史跨校教师绑定保留在夹具中，确认它不再扩大管理员的实际管理范围。
	if scope.AllowsSchool(schoolB) || scope.managesSchool(schoolB) || !scope.managesSchool(schoolA) {
		t.Fatalf("unexpected actual mixed school scope: %#v", scope)
	}
	for _, operation := range []string{"create", "activation", "recovery", "status", "profile", "access"} {
		for _, school := range []string{schoolA, schoolB} {
			t.Run(operation+"/"+map[bool]string{true: "managed", false: "teaching"}[school == schoolA], func(t *testing.T) {
				target, token := uuid.NewString(), HashToken(uuid.NewString())
				status := "active"
				if operation == "activation" {
					status = "invited"
				}
				execAuthScopeFixture(t, ctx, db, `INSERT INTO app_user(id,tenant_id,school_id,username,display_name,password_hash,status,teaching_subjects) VALUES($1::uuid,$2,$3,'target-' || $1::text,'Original','old-hash',$4,'{mathematics}')`, target, tenant, school, status)
				execAuthScopeFixture(t, ctx, db, `INSERT INTO user_role(tenant_id,user_id,role_id) VALUES($1,$2,$3)`, tenant, target, roles["teacher"])
				execAuthScopeFixture(t, ctx, db, `INSERT INTO auth_activation(tenant_id,user_id,token_hash,expires_at) VALUES($1,$2,$3,now()+interval '1 hour')`, tenant, target, HashToken("activation-"+target))
				execAuthScopeFixture(t, ctx, db, `INSERT INTO auth_recovery(tenant_id,user_id,token_hash,created_by,expires_at) VALUES($1,$2,$3,$4,now()+interval '1 hour')`, tenant, target, HashToken("recovery-"+target), actor.ID)
				before := managedSchoolDatabaseSnapshot(t, ctx, db)
				err := runManagedSchoolMutation(ctx, store, actor, scope, operation, target, school, token)
				if school == schoolA {
					if err != nil {
						t.Fatalf("managed school %s failed: %v", operation, err)
					}
					return
				}
				if !errors.Is(err, ErrOrganizationScope) {
					t.Fatalf("foreign teaching school %s error=%v", operation, err)
				}
				if after := managedSchoolDatabaseSnapshot(t, ctx, db); after != before {
					t.Fatal("rejected management changed accounts, authorization, or tokens")
				}
			})
		}
	}
	t.Run("list", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/users?q=target", nil)
		req = req.WithContext(WithAccessScope(WithUser(ctx, actor), scope))
		rec := httptest.NewRecorder()
		NewHandler(store, time.Hour).ListManagedUsers(rec, req)
		var response struct {
			Users []ManagedUser `json:"users"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &response) != nil || len(response.Users) == 0 {
			t.Fatalf("list failed: status=%d body=%s", rec.Code, rec.Body.String())
		}
		for _, user := range response.Users {
			if user.SchoolID != schoolA {
				t.Fatalf("foreign teaching school exposed account: %+v", user)
			}
		}
	})
}

func managedSchoolDatabaseSnapshot(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	var result strings.Builder
	for _, table := range []string{"app_user", "user_role", "teacher_class", "auth_activation", "auth_recovery", "auth_session", "auth_trusted_device"} {
		var data string
		if err := db.QueryRowContext(ctx, "SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY id),'[]'::jsonb)::text FROM "+table+" t").Scan(&data); err != nil {
			t.Fatal(err)
		}
		result.WriteString(data)
	}
	return result.String()
}

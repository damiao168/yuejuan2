package auth

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/config"
	dbpool "edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 使用正式租户连接器和非特权登录角色；普通表克隆不会复制 RLS，单用 owner 连接会漏掉登录前读不到学生的问题。
func TestPostgresStudentLoginEstablishesTenantBeforeReadingProtectedStudent(t *testing.T) {
	// 登录按公开代码跨学校判重，必须在包含正式解析函数和约束的独立迁移库中验证。
	ctx := t.Context()
	owner, runtime, _ := sessionTenantRLSFixture(t)
	tenant, school, student, account := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO tenant(id,tenant_id,name,code,status) VALUES($1,$1,'Synthetic login institution','login-rls-tenant','active')`, tenant)
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO school(id,tenant_id,name,code,status) VALUES($1,$2,'Synthetic login school','LOGIN053','active')`, school, tenant)
	execAuthScopeFixture(t, ctx, owner, `
WITH school_year AS (
  INSERT INTO academic_year(tenant_id,school_id,name,start_year,end_year,starts_at,ends_at)
  VALUES($1,$2,'Synthetic year',2026,2027,'2026-09-01','2027-08-31') RETURNING id
), cohort AS (
  INSERT INTO grade_cohort(tenant_id,school_id,education_stage,entry_year,expected_graduation_year,name)
  VALUES($1,$2,'junior',2026,2029,'Synthetic cohort') RETURNING id
), year_grade AS (
  INSERT INTO grade(tenant_id,school_id,name,status,academic_year_id,grade_cohort_id)
  SELECT $1,$2,'Synthetic grade','active',y.id,c.id FROM school_year y CROSS JOIN cohort c
  RETURNING id,academic_year_id,grade_cohort_id
), room AS (
  INSERT INTO school_class(tenant_id,school_id,grade_id,academic_year_id,grade_cohort_id,name,code,status)
  SELECT $1,$2,id,academic_year_id,grade_cohort_id,'Synthetic class','1','active' FROM year_grade RETURNING id
)
INSERT INTO student(id,tenant_id,school_id,class_id,student_no,name,status)
SELECT $3,$1,$2,id,'00123','Synthetic student','active' FROM room`, tenant, school, student)
	hash, err := HashPassword("SyntheticStudent123!")
	if err != nil {
		t.Fatal(err)
	}
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO app_user(id,tenant_id,school_id,student_id,username,display_name,password_hash,status,must_change_password) VALUES($1,$2,$3,$4,'student_internal','Synthetic student',$5,'active',true)`, account, tenant, school, student, hash)
	var invisible bool
	if err := runtime.QueryRowContext(ctx, `SELECT row_security_active('public.school') AND row_security_active('public.student')
 AND NOT EXISTS (SELECT FROM school WHERE id=$1) AND NOT EXISTS (SELECT FROM student WHERE id=$2)`, school, student).Scan(&invisible); err != nil || !invisible {
		t.Fatalf("anonymous runtime must not read schools or students: %v", err)
	}
	store := NewPostgresStore(runtime)
	user, err := store.FindUserByLogin(ctx, "LOGIN053", "00123")
	if err != nil || user.ID != account || !user.MustChangePassword || !CheckPassword(user.PasswordHash, "SyntheticStudent123!") {
		t.Fatalf("student school login failed under runtime RLS: user=%q err=%v", user.ID, err)
	}
	if _, err := store.FindUserByLogin(ctx, "login-rls-tenant", "00123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("tenant code must not replace school code for student number: %v", err)
	}
	if _, err := store.FindUserByLogin(ctx, "LOGIN053", "student_internal"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("internal student username became public login alias: %v", err)
	}
	// 同名学校跨租户时拒绝定位，不能由学生表的 RLS 可见性替调用方选择一个学校。
	otherTenant := uuid.NewString()
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO tenant(id,tenant_id,name,code,status) VALUES($1,$1,'Other synthetic institution','other-login-tenant','active')`, otherTenant)
	execAuthScopeFixture(t, ctx, owner, `INSERT INTO school(id,tenant_id,name,code,status) VALUES($1,$2,'Other synthetic school','LOGIN053','active')`, uuid.NewString(), otherTenant)
	if _, err := store.FindUserByLogin(ctx, "LOGIN053", "00123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("ambiguous school code must fail closed: %v", err)
	}
}

// 单连接池连续处理不同登录，验证租户会重新绑定。先关闭运行连接，再由夹具所有者回收临时登录角色。
func loginRLSRuntime(t *testing.T, ctx context.Context, owner *sql.DB, dsn, database, searchPath string) *sql.DB {
	t.Helper()
	return loginRLSPool(t, ctx, owner, dsn, database, searchPath, false)
}

// 两类池使用同样的受限登录角色，只有维护池的连接器接受维护上下文。
func loginRLSPool(t *testing.T, ctx context.Context, owner *sql.DB, dsn, database, searchPath string, maintenance bool) *sql.DB {
	t.Helper()
	role, password := "login_rls_"+strings.ReplaceAll(uuid.NewString(), "-", ""), uuid.NewString()
	quotedRole := pgx.Identifier{role}.Sanitize()
	execAuthScopeFixture(t, ctx, owner, `CREATE ROLE `+quotedRole+` LOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS PASSWORD '`+password+`'`)
	t.Cleanup(func() {
		if _, err := owner.ExecContext(context.Background(), `DROP ROLE `+quotedRole); err != nil {
			t.Errorf("remove synthetic login role: %v", err)
		}
	})
	execAuthScopeFixture(t, ctx, owner, `GRANT edugrade_tenant_runtime TO `+quotedRole)
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	// pgx 的 ConnString 保留原始输入，不会反映修改后的 User/Database。显式生成夹具专用 URL。
	connection := url.URL{Scheme: "postgres", Host: net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port))), User: url.UserPassword(role, password), Path: "/" + database}
	params := url.Values{"search_path": {searchPath}}
	if cfg.TLSConfig == nil {
		params.Set("sslmode", "disable")
	}
	connection.RawQuery = params.Encode()
	open := dbpool.OpenPostgres
	if maintenance {
		open = dbpool.OpenMaintenancePostgres
	}
	runtime, closeRuntime, err := open(config.PostgresConfig{DSN: connection.String(), TenantRLSEnabled: true, MaxOpenConns: 1, MaxIdleConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRuntime() })
	return runtime
}

package server

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/platformschools"
	"github.com/google/uuid"
)

// 平台只读成员页需要展示未使用邀请的有效期。借用目标租户的范围只适用于已授权的该次查询。
func TestPlatformMemberActivationTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresUsers(t, admin, "platform", []string{"platform_admin"})
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRLSRouter(runtime, maintenanceRLSFixturePool(t, admin, dsn))
	platform := e2eLoginWithTenant(t, router, "platform", "platform_admin", e2ePassword)
	tenantAdmin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	type example struct {
		tenant, school, manager, user, hash string
		expiry                              time.Time
	}
	var fixtures [2]example
	ctx := t.Context()
	for i := range fixtures {
		f := &fixtures[i]
		// 低权连接经过正式平台开户。首管角色必须落在新租户，学校汇总和登录鉴权都应立即可见。
		code := "members-" + uuid.NewString()[:8]
		created := e2ePostJSON(t, router, http.MethodPost, "/api/v1/tenants", platform, story056JSON(t, map[string]string{
			"name": "Synthetic member school", "code": code, "admin_username": "member_admin",
			"admin_display_name": "Synthetic manager", "admin_password": "SyntheticAdmin123!",
		}), http.StatusCreated)
		f.tenant = e2eString(t, created["tenant"].(map[string]any), "id")
		if err := runtime.QueryRowContext(db.WithTenant(ctx, auth.PlatformTenantID), `
SELECT school_id::text,admin_id::text FROM platform_school_metrics
WHERE tenant_id=$1 AND admin_count=1 AND active_admin_count=1`, f.tenant).Scan(&f.school, &f.manager); err != nil {
			t.Fatalf("missing provisioned school administrator: %v", err)
		}
		manager := e2eLoginWithTenant(t, router, code, "member_admin", "SyntheticAdmin123!")
		e2eGetJSON(t, router, "/api/v1/schools", manager, http.StatusOK)

		// 同一受邀成员兼任教师和阅卷人。学生与服务账号即使处于启用状态，也不能计入成员总数。
		f.user, f.hash = uuid.NewString(), auth.HashToken(uuid.NewString())
		bookmarkExec(t, admin, `INSERT INTO app_user(tenant_id,id,school_id,username,display_name,password_hash,status)
VALUES($1,$2,$3,'invited-member','Synthetic member','unused','invited'),
      ($1,gen_random_uuid(),$3,'hidden-student','Synthetic student','unused','active'),
      ($1,gen_random_uuid(),NULL,'hidden-worker','Synthetic worker','unused','active')`, f.tenant, f.user, f.school)
		bindings, err := runtime.ExecContext(db.WithTenant(ctx, f.tenant), `
INSERT INTO user_role(tenant_id,user_id,role_id,data_scope)
SELECT u.tenant_id,u.id,r.id,jsonb_build_object('scope',r.scope_type)
FROM (VALUES ('invited-member','teacher'),('invited-member','grader'),
             ('hidden-student','student'),('hidden-worker','ocr_worker')) b(username,code)
JOIN app_user u ON u.tenant_id=$1 AND u.username=b.username
JOIN role r ON r.tenant_id=u.tenant_id AND r.code=b.code AND r.deleted_at IS NULL`, f.tenant)
		if err != nil {
			t.Fatal(err)
		}
		if count, err := bindings.RowsAffected(); err != nil || count != 4 {
			t.Fatalf("expected four member bindings, got %d: %v", count, err)
		}
		if err := admin.QueryRowContext(ctx, `INSERT INTO auth_activation(tenant_id,user_id,token_hash,expires_at)
VALUES($1,$2,$3,now()+interval '1 hour') RETURNING expires_at`, f.tenant, f.user, f.hash).Scan(&f.expiry); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []example{fixtures[0], fixtures[1], fixtures[0]} {
		path := "/api/v1/platform/schools/" + f.tenant + "/members"
		e2eGetJSON(t, router, path+"?status=invited", tenantAdmin, http.StatusForbidden)
		body, err := json.Marshal(e2eGetJSON(t, router, path+"?status=invited", platform, http.StatusOK))
		if err != nil {
			t.Fatal(err)
		}
		var result platformschools.MembersResult
		if err = json.Unmarshal(body, &result); err != nil || len(result.Members) != 1 {
			t.Fatalf("invited member count %d: %v", len(result.Members), err)
		}
		member := result.Members[0]
		want := platformschools.MemberSummary{Total: 2, Active: 1, Invited: 1, Admins: 1, Teachers: 1, Graders: 1}
		if result.Summary != want || member.SchoolID != f.school || !slices.Equal(member.Roles, []string{"grader", "teacher"}) {
			t.Fatalf("unexpected school member summary or roles: %+v %v", result.Summary, member.Roles)
		}
		if member.ID != f.user || member.ActivationExpiresAt == nil || !member.ActivationExpiresAt.Equal(f.expiry) || strings.Contains(string(body), f.hash) {
			t.Fatal("platform projection lost the target invitation expiry or disclosed credential data")
		}
		body, err = json.Marshal(e2eGetJSON(t, router, path+"?status=active", platform, http.StatusOK))
		if err != nil {
			t.Fatal(err)
		}
		var active platformschools.MembersResult
		if err = json.Unmarshal(body, &active); err != nil || len(active.Members) != 1 ||
			active.Members[0].ID != f.manager || !slices.Equal(active.Members[0].Roles, []string{"school_admin"}) {
			t.Fatalf("active members must contain only the school administrator: count=%d err=%v", len(active.Members), err)
		}
		var n int
		if err := runtime.QueryRowContext(db.WithTenant(ctx, auth.PlatformTenantID), `SELECT count(*) FROM user_role WHERE tenant_id=$1`, f.tenant).Scan(&n); err != nil || n != 0 {
			t.Fatalf("platform connection retained role access: count=%d err=%v", n, err)
		}
		if err := runtime.QueryRowContext(db.WithTenant(ctx, auth.PlatformTenantID), `SELECT count(*) FROM auth_activation WHERE user_id=$1`, f.user).Scan(&n); err != nil || n != 0 {
			t.Fatalf("platform connection retained invitation access: count=%d err=%v", n, err)
		}
	}
}

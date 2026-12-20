package auth

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestPostgresAccountProfileUpdate(t *testing.T) {
	ctx, db := authScopePostgresFixture(t)
	for _, table := range []string{"tenant", "auth_activation", "auth_recovery"} {
		execAuthScopeFixture(t, ctx, db, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING INDEXES)")
	}
	tenant, id, school, role := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	execAuthScopeFixture(t, ctx, db, `INSERT INTO tenant(id,tenant_id,name,code,status) VALUES($1,$1,'Synthetic','profile-test','active')`, tenant)
	execAuthScopeFixture(t, ctx, db, `INSERT INTO app_user(id,tenant_id,school_id,username,display_name,password_hash,status,employee_no,phone_normalized,teaching_subjects)
VALUES($1,$2,$3,'teacher','Original','unused','active','T-1','+8613800138000','{mathematics,physics}'),
      ($4,$2,NULL,'other','Other','unused','active','139-0013-9000','+8613700137000','{}')`, id, tenant, school, uuid.NewString())
	execAuthScopeFixture(t, ctx, db, `INSERT INTO role(id,tenant_id,code,name,scope_type) VALUES($1,$2,'teacher','Teacher','exam_task')`, role, tenant)
	execAuthScopeFixture(t, ctx, db, `INSERT INTO user_role(tenant_id,user_id,role_id) VALUES($1,$2,$3)`, tenant, id, role)
	for _, token := range []string{"current", "second"} {
		execAuthScopeFixture(t, ctx, db, `INSERT INTO auth_session(tenant_id,user_id,token_hash,device_id,expires_at) VALUES($1,$2,$3,$4,now()+interval '1 hour')`, tenant, id, HashToken(token), token)
	}
	execAuthScopeFixture(t, ctx, db, `INSERT INTO auth_trusted_device(tenant_id,user_id,token_hash,expires_at) VALUES($1,$2,$3,now()+interval '1 hour')`, tenant, id, HashToken("device"))
	execAuthScopeFixture(t, ctx, db, `INSERT INTO auth_activation(tenant_id,user_id,token_hash,expires_at) VALUES($1,$2,$3,now()+interval '1 hour')`, tenant, id, HashToken("activation"))
	execAuthScopeFixture(t, ctx, db, `INSERT INTO auth_recovery(tenant_id,user_id,token_hash,created_by,expires_at) VALUES($1,$2,$3,$2,now()+interval '1 hour')`, tenant, id, HashToken("recovery"))

	store := NewPostgresStore(db)
	actor := User{ID: id, TenantID: tenant}
	input := UpdateAccountProfileInput{DisplayName: "Updated", EmployeeNo: "T-1", ExpectedDisplayName: "Original", ExpectedEmployeeNo: "T-1", ExpectedPhoneMasked: "138****8000"}
	update := func(patch UpdateAccountProfileInput) (AccountProfile, bool, error) {
		return store.UpdateAccountProfile(ctx, actor, HashToken("current"), patch)
	}
	// 克隆表没有学籍外键。在没有学生角色时单独构造学籍绑定，验证工号限制不只依赖前端角色。
	execAuthScopeFixture(t, ctx, db, `UPDATE app_user SET student_id=$2 WHERE id=$1`, id, uuid.NewString())
	studentPatch := input
	studentPatch.EmployeeNo = "T-3"
	if _, _, err := update(studentPatch); !errors.Is(err, ErrUserStatusForbidden) {
		t.Fatalf("student claimed employee number: %v", err)
	}
	execAuthScopeFixture(t, ctx, db, `UPDATE app_user SET student_id=NULL WHERE id=$1`, id)
	// 与旧工号、用户名、完整手机号、可作手机号使用的工号交叉核对。
	for _, tc := range []struct{ employee, phone string }{
		{"139-0013-9000", ""}, {"other", ""}, {"13700137000", ""}, {"T-1", "13700137000"}, {"T-1", "13900139000"},
	} {
		patch := input
		patch.EmployeeNo = tc.employee
		if tc.phone != "" {
			patch.Phone = &tc.phone
		}
		if _, _, err := update(patch); !errors.Is(err, ErrIdentityExists) {
			t.Fatalf("alias collision: %v", err)
		}
	}
	// 两份保存使用同一份旧值。姓名变更不会撤销会话，后到请求必须由旧值检查拦截。
	results := make(chan error, 2)
	for _, name := range []string{"Name A", "Name B"} {
		go func() {
			patch := input
			patch.DisplayName = name
			user, changed, err := update(patch)
			if err == nil && (changed || user.DisplayName != name || user.SchoolID != school || user.Username != "teacher" ||
				!slices.Equal(user.TeachingSubjects, []string{"mathematics", "physics"}) || !slices.Equal(user.Roles, []string{"teacher"})) {
				err = errors.New("rename changed login, school, role or subjects")
			}
			results <- err
		}()
	}
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, ErrManagedUserProfileConflict) || b == nil && errors.Is(a, ErrManagedUserProfileConflict)) {
		t.Fatalf("concurrent rename errors: %v, %v", a, b)
	}
	profile, err := store.ReadAccountProfile(ctx, tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	input.ExpectedDisplayName = profile.DisplayName
	input.EmployeeNo = "T-3"
	newPhone := "13899998000"
	input.Phone = &newPhone
	checkState := func(wantEpoch, wantCredentials int, wantEmployee, wantPhone string) {
		t.Helper()
		var epoch, live int
		var employee, phone string
		err := db.QueryRowContext(ctx, `SELECT security_epoch, employee_no, phone_normalized,
 (SELECT count(*) FROM auth_session WHERE tenant_id=$1 AND user_id=$2 AND revoked_at IS NULL) +
 (SELECT count(*) FROM auth_trusted_device WHERE tenant_id=$1 AND user_id=$2 AND revoked_at IS NULL) +
 (SELECT count(*) FROM auth_recovery WHERE tenant_id=$1 AND user_id=$2 AND used_at IS NULL) +
 (SELECT count(*) FROM auth_activation WHERE tenant_id=$1 AND user_id=$2 AND used_at IS NULL)
FROM app_user WHERE tenant_id=$1 AND id=$2`, tenant, id).Scan(&epoch, &employee, &phone, &live)
		if err != nil || epoch != wantEpoch || live != wantCredentials || employee != wantEmployee || phone != wantPhone {
			t.Fatalf("unexpected credentials epoch=%d live=%d error=%v", epoch, live, err)
		}
	}
	// 最后一个撤销操作失败时必须一并回滚资料、安全版本和此前已撤销的凭据。
	execAuthScopeFixture(t, ctx, db, `ALTER TABLE auth_activation ADD CONSTRAINT force_activation_failure CHECK (used_at IS NULL)`)
	if _, _, err := update(input); err == nil {
		t.Fatal("credential revocation failure ignored")
	}
	checkState(1, 5, "T-1", "+8613800138000")
	execAuthScopeFixture(t, ctx, db, `ALTER TABLE auth_activation DROP CONSTRAINT force_activation_failure`)
	updated, changed, err := update(input)
	if err != nil || !changed || updated.PhoneMasked != "138****8000" || updated.EmployeeNo != "T-3" {
		t.Fatalf("identity update: %+v %v", updated, err)
	}
	checkState(2, 0, "T-3", "+8613899998000")
	if _, _, err := update(input); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("old session reused: %v", err)
	}
}

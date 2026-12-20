package questionbank

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
	"github.com/google/uuid"
)

func TestPostgresACLSetWritesPreserveGrantsAndRollBackOnMemberFailure(t *testing.T) {
	f := newReferenceImportFixture(t)
	ctx := t.Context()
	tenant, actor := f.scope.TenantID, f.scope.ActorID
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// LIKE 不复制外键；补回组删除级联，防止测试留下生产中会一并删除的成员与动作。
	exec(`ALTER TABLE question_bank_group_acl ADD FOREIGN KEY (tenant_id,bank_id,group_id)
REFERENCES question_bank_group(tenant_id,bank_id,id) ON DELETE CASCADE`)
	exec(`ALTER TABLE question_bank_group_member ADD FOREIGN KEY (tenant_id,group_id)
REFERENCES question_bank_group(tenant_id,id) ON DELETE CASCADE`)
	historicalUser, member := uuid.NewString(), uuid.NewString()
	for _, id := range []string{historicalUser, member} {
		exec(`INSERT INTO app_user(id,tenant_id,username,display_name,password_hash,status)
VALUES($1,$2,$1::uuid::text,'synthetic','not-a-real-password','active')`, id, tenant)
	}
	exec(`UPDATE app_user SET deleted_at=now() WHERE tenant_id=$1 AND id=$2`, tenant, historicalUser)
	exec(`INSERT INTO question_bank_acl(tenant_id,bank_id,user_id,action)
VALUES($1,$2,$3,'manage'),($1,$2,$4,'publish'),($1,$2,$5,'statistics')`, tenant, f.bank, actor, historicalUser, f.viewer)
	customGroupID, oldGroupID, requestedGroupID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO question_bank_group(id,tenant_id,bank_id,name,created_by)
VALUES($1,$3,$4,'historical',$5),($2,$3,$4,'old preset',$5)`, customGroupID, oldGroupID, tenant, f.bank, actor)
	exec(`INSERT INTO question_bank_group_acl(tenant_id,bank_id,group_id,action)
VALUES($1,$2,$3,'edit'),($1,$2,$4,'read'),($1,$2,$4,'statistics')`, tenant, f.bank, customGroupID, oldGroupID)
	exec(`INSERT INTO question_bank_group_member(tenant_id,group_id,user_id) VALUES($1,$2,$4),($1,$3,$5)`,
		tenant, customGroupID, oldGroupID, historicalUser, f.viewer)
	invalid := UpdateACLInput{Bindings: []ACLBinding{{UserID: member}, {UserID: strings.ReplaceAll(member, "-", "")}}}
	if err := validateACLActiveUsers(ctx, f.db, f.scope, invalid); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("noncanonical duplicate must not become a valid grant: %v", err)
	}
	before, err := f.store.GetACL(ctx, f.scope, f.bank)
	if err != nil {
		t.Fatal(err)
	}

	input := UpdateACLInput{
		ExpectedRevision: before.Revision,
		Bindings:         []ACLBinding{{UserID: f.viewer, Preset: "Viewer", Actions: []string{"manage"}}, {UserID: member, Preset: "Author"}},
		Groups: []ACLGroup{
			{ID: requestedGroupID, Name: " Reviewers ", Preset: "Reviewer", MemberIDs: []string{f.viewer, member}},
			{Name: "Managers", Preset: "Manager", MemberIDs: []string{member}},
			{Name: "Empty", Preset: "Viewer"},
		},
	}
	// 模拟批量写到成员才触发约束失败；之前的删除、组和动作以及收据都须回滚。
	exec(`ALTER TABLE question_bank_group_member ADD CONSTRAINT fixture_member_guard CHECK (user_id <> '` + member + `'::uuid)`)
	commandCtx := commandreceipt.WithID(ctx, "acl-set-write")
	if _, err := f.store.UpdateACL(commandCtx, f.scope, f.bank, input); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("member failure=%v", err)
	}
	afterFailure, err := f.store.GetACL(ctx, f.scope, f.bank)
	if err != nil || !reflect.DeepEqual(afterFailure, before) {
		t.Fatalf("rollback changed ACL: %+v, %v", afterFailure, err)
	}
	exec(`ALTER TABLE question_bank_group_member DROP CONSTRAINT fixture_member_guard`)
	after, err := f.store.UpdateACL(commandCtx, f.scope, f.bank, input)
	if err != nil || after.Revision != before.Revision+1 {
		t.Fatalf("retry revision=%d err=%v", after.Revision, err)
	}
	bindings := map[string]ACLBinding{}
	for _, binding := range after.Bindings {
		bindings[binding.UserID] = binding
	}
	if len(bindings) != 4 || !slices.Contains(bindings[actor].Actions, "manage") || bindings[f.viewer].Preset != "Viewer" ||
		bindings[member].Preset != "Author" || !slices.Equal(bindings[historicalUser].Actions, []string{"publish"}) {
		t.Fatalf("bindings = %+v", bindings)
	}
	groups := map[string]ACLGroup{}
	for _, group := range after.Groups {
		groups[group.Name] = group
	}
	reviewers, managers, empty, historical := groups["Reviewers"], groups["Managers"], groups["Empty"], groups["historical"]
	if len(groups) != 4 || reviewers.ID != requestedGroupID || reviewers.Preset != "Reviewer" ||
		len(reviewers.MemberIDs) != 2 || !slices.Contains(reviewers.MemberIDs, f.viewer) || !slices.Contains(reviewers.MemberIDs, member) ||
		!validID(managers.ID) || managers.Preset != "Manager" || !slices.Equal(managers.MemberIDs, []string{member}) ||
		empty.Preset != "Viewer" || len(empty.MemberIDs) != 0 ||
		historical.ID != customGroupID || !slices.Equal(historical.MemberIDs, []string{historicalUser}) {
		t.Fatalf("groups = %+v", groups)
	}
	if replay, err := f.store.UpdateACL(commandCtx, f.scope, f.bank, input); err != nil || !reflect.DeepEqual(replay, after) {
		t.Fatalf("replay = %+v, %v", replay, err)
	}
}

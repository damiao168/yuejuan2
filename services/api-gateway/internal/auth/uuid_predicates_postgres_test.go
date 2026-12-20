package auth

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPostgresAuthUUIDPaginationAndSchoolIsolation(t *testing.T) {
	ctx, db := managedSchoolPostgresFixture(t)
	execAuthScopeFixture(t, ctx, db, "CREATE TABLE audit_log_scope (LIKE public.audit_log_scope INCLUDING ALL)")
	store := NewPostgresStore(db)
	tenant, role := uuid.NewString(), uuid.NewString()
	const (
		otherSchool = "21111111-2222-4333-8444-5555555555aa"
		low         = "31111111-2222-4333-8444-5555555555aa"
		high        = "31111111-2222-4333-8444-5555555555ab"
		foreign     = "31111111-2222-4333-8444-5555555555ac"
		unbound     = "31111111-2222-4333-8444-5555555555ad"
	)
	now := time.Now().UTC().Truncate(time.Microsecond)
	execAuthScopeFixture(t, ctx, db, `INSERT INTO role(id,tenant_id,code,name,scope_type) VALUES($1,$2,'school_admin','Synthetic manager','school')`, role, tenant)
	for _, user := range []struct{ id, school string }{{low, authSQLSchoolID}, {high, authSQLSchoolID}, {foreign, otherSchool}, {unbound, ""}} {
		execAuthScopeFixture(t, ctx, db, `INSERT INTO app_user(id,tenant_id,school_id,username,display_name,password_hash,status,created_at)
VALUES($1::uuid,$2,NULLIF($3,'')::uuid,$1::text,'Synthetic manager','unused','active',$4)`, user.id, tenant, user.school, now)
		execAuthScopeFixture(t, ctx, db, `INSERT INTO user_role(tenant_id,user_id,role_id) VALUES($1,$2,$3)`, tenant, user.id, role)
		if user.school == "" {
			continue
		}
		execAuthScopeFixture(t, ctx, db, `INSERT INTO audit_log(id,tenant_id,action,target_type,created_at) VALUES($1,$2,'synthetic.test','user',$3)`, user.id, tenant, now)
		execAuthScopeFixture(t, ctx, db, `INSERT INTO audit_log_scope(audit_id,tenant_id,school_id,happened_at) VALUES($1,$2,$3,$4)`, user.id, tenant, user.school, now)
	}

	// 外校记录的 ID 排在最前面。两个有效账号创建时间相同，必须先按学校过滤再按 UUID 翻页。
	schools := []string{authSQLSchoolID, strings.ToUpper(otherSchool), otherSchool + "," + authSQLSchoolID, "invalid"}
	users := ManagedUserFilter{RestrictSchools: true, SchoolIDs: schools, Limit: 1}
	audits := AuditFilter{ScopeMode: "school", SchoolIDs: schools, Limit: 1}
	for _, want := range []string{high, low} {
		page, err := store.ListManagedUsers(ctx, tenant, users)
		if err != nil || len(page) != 1 || page[0].ID != want {
			t.Fatalf("user page, want %s, got %+v, err=%v", want, page, err)
		}
		logs, err := store.ListAudits(ctx, tenant, audits)
		if err != nil || len(logs) != 1 || logs[0].ID != want {
			t.Fatalf("audit page, want %s, got %+v, err=%v", want, logs, err)
		}
		users.CursorID, users.CursorCreatedAt = page[0].ID, page[0].CreatedAt
		audits.CursorID, audits.CursorCreatedAt = logs[0].ID, logs[0].CreatedAt
	}
	if page, err := store.ListManagedUsers(ctx, tenant, ManagedUserFilter{UserID: low}); err != nil || len(page) != 1 || page[0].ID != low {
		t.Fatalf("exact account lookup: %+v, err=%v", page, err)
	}

	// 有学校的管理员不能替代唯一一个未绑定学校的管理员，反过来也一样。
	actor := User{ID: uuid.NewString(), TenantID: tenant, Roles: []string{"tenant_admin"}}
	for _, id := range []string{unbound, foreign, high, low} {
		_, _, err := store.UpdateManagedUserStatus(ctx, actor, AccessScope{TenantWide: true}, id, "disabled")
		if id == high {
			if err != nil {
				t.Fatalf("disable one of two local managers: %v", err)
			}
		} else if !errors.Is(err, ErrLastSchoolAdmin) {
			t.Fatalf("disable last manager %s: %v", id, err)
		}
	}
}

func TestPostgresAuthUUIDSchoolAndBatchBoundaries(t *testing.T) {
	ctx, db := managedSchoolPostgresFixture(t)
	for _, table := range []string{"answer_segment", "subjective_grading_batch"} {
		execAuthScopeFixture(t, ctx, db, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING INDEXES)")
	}
	store := NewPostgresStore(db)
	tenant, actor, ownExam, otherExam := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	const (
		otherSchool  = "21111111-2222-4333-8444-5555555555aa"
		ownSegment   = "41111111-2222-4333-8444-5555555555aa"
		otherSegment = "41111111-2222-4333-8444-5555555555bb"
	)
	for _, item := range []struct{ school, exam, segment string }{{authSQLSchoolID, ownExam, ownSegment}, {otherSchool, otherExam, otherSegment}} {
		submission := uuid.NewString()
		execAuthScopeFixture(t, ctx, db, `INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES($1,$2,$3,'Synthetic exam','math','quiz',10,'grading','ai_assisted','manual_after_confirmation',$4)`, item.exam, tenant, item.school, actor)
		execAuthScopeFixture(t, ctx, db, `INSERT INTO submission(id,tenant_id,exam_id,source_type,status,collected_by)
VALUES($1,$2,$3,'manual_import','created',$4)`, submission, tenant, item.exam, actor)
		execAuthScopeFixture(t, ctx, db, `INSERT INTO answer_segment(id,tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status)
VALUES($1,$2,$3,$4,$5,'1','{}','manual','accepted')`, item.segment, tenant, submission, uuid.NewString(), uuid.NewString())
	}
	// 只给出声明，不给账号另绑学校。外校的非规范 ID 不能派生任何考试范围。
	declared := []string{authSQLSchoolID, strings.ToUpper(otherSchool), authSQLSchoolID + "," + otherSchool}
	user := User{ID: actor, TenantID: tenant, Roles: []string{"school_admin"}, DataScope: map[string]any{"school_admin": map[string]any{"scope": "school", "school_ids": declared}}}
	scope, err := store.ResolveAccessScope(ctx, user)
	if err != nil || !slices.Equal(scope.ManagedSchoolIDs(), []string{authSQLSchoolID}) || !scope.AllowsExam(ownExam) || scope.AllowsExam(otherExam) {
		t.Fatalf("unexpected school or derived exam scope: %+v, err=%v", scope, err)
	}
	// 一批中只有规范 ID 能关联答题区域。没有匹配或匹配到多个考试时均不能生成资源边界。
	for _, tc := range []struct {
		ids  []string
		want error
	}{
		{[]string{"invalid", strings.ToUpper(ownSegment), strings.ReplaceAll(ownSegment, "-", "")}, ErrResourceBoundaryNotFound},
		{[]string{ownSegment, "invalid", strings.ToUpper(otherSegment)}, nil},
		{[]string{ownSegment, otherSegment}, ErrResourceBoundaryNotFound},
	} {
		batch := uuid.NewString()
		execAuthScopeFixture(t, ctx, db, `INSERT INTO subjective_grading_batch(id,tenant_id,idempotency_key,segment_ids,total_count,created_by)
VALUES($1::uuid,$2,$1::text,to_jsonb($3::text[]),cardinality($3::text[]),$4)`, batch, tenant, tc.ids, actor)
		boundary, err := store.ResolveResourceBoundary(ctx, scope, "subjective_grading_batch", batch)
		if !errors.Is(err, tc.want) || (err == nil && (boundary.ExamID != ownExam || boundary.SchoolID != authSQLSchoolID)) {
			t.Errorf("segments %v resolved to %+v, err=%v, want %v", tc.ids, boundary, err, tc.want)
		}
	}
}

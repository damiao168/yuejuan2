package auth

import (
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestPostgresAssignedScopeCombinesOnlyCurrentActorTasks(t *testing.T) {
	ctx, db := authScopePostgresFixture(t)
	tenant, otherTenant, actor, otherActor := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exam, submission, secondSubmission := uuid.NewString(), uuid.NewString(), uuid.NewString()
	reviewID, returnedID, arbitrationID := uuid.NewString(), uuid.NewString(), uuid.NewString()

	addReview := func(id, ownerTenant, assignedTo, examID, submissionID, status string, deleted bool) {
		execAuthScopeFixture(t, ctx, db, `
INSERT INTO review_task (id,tenant_id,assigned_to,exam_id,submission_id,question_id,question_no,
    answer_segment_id,anonymous_code,source,status,created_by,deleted_at)
VALUES ($1,$2,$3,$4,$5,gen_random_uuid(),'1',gen_random_uuid(),'synthetic','manual_sample',$6,$3,
    CASE WHEN $7::boolean THEN now() END)`, id, ownerTenant, assignedTo, examID, submissionID, status, deleted)
	}
	addArbitration := func(id, ownerTenant, assignedTo, examID, submissionID, status string, deleted bool) {
		execAuthScopeFixture(t, ctx, db, `
INSERT INTO arbitration_task (id,tenant_id,assigned_to,exam_id,submission_id,double_mark_session_id,
    question_id,question_no,answer_segment_id,anonymous_code,first_reviewer_id,second_reviewer_id,
    first_score,second_score,score_difference,status,created_by,deleted_at)
VALUES ($1,$2,$3,$4,$5,gen_random_uuid(),gen_random_uuid(),'1',gen_random_uuid(),'synthetic',
    gen_random_uuid(),gen_random_uuid(),1,2,1,$6,$3,CASE WHEN $7::boolean THEN now() END)`,
			id, ownerTenant, assignedTo, examID, submissionID, status, deleted)
	}
	addReview(reviewID, tenant, actor, exam, submission, "assigned", false)
	addReview(returnedID, tenant, actor, exam, secondSubmission, "returned", false)
	addArbitration(arbitrationID, tenant, actor, exam, submission, "assigned", false)

	// 每个被排除的任务有独立考试及答卷，用集合断言同时捕捉任何越范围的派生 ID。
	for _, tc := range []struct {
		tenant, actor, status string
		deleted               bool
	}{
		{otherTenant, actor, "assigned", false},
		{tenant, otherActor, "assigned", false},
		{tenant, actor, "submitted", false},
		{tenant, actor, "assigned", true},
	} {
		addReview(uuid.NewString(), tc.tenant, tc.actor, uuid.NewString(), uuid.NewString(), tc.status, tc.deleted)
		addArbitration(uuid.NewString(), tc.tenant, tc.actor, uuid.NewString(), uuid.NewString(), tc.status, tc.deleted)
	}

	user := User{
		ID: actor, TenantID: tenant, Roles: []string{"teacher"},
		DataScope: map[string]any{"teacher": map[string]any{"scope": "exam_task"}},
	}
	scope, err := NewPostgresStore(db).ResolveAccessScope(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		got, want []string
	}{
		{"review tasks", scope.ReviewTaskIDs, []string{reviewID, returnedID}},
		{"arbitration tasks", scope.ArbitrationTaskIDs, []string{arbitrationID}},
		{"exams", scope.ExamIDs, []string{exam}},
		{"submissions", scope.SubmissionIDs, []string{submission, secondSubmission}},
	} {
		slices.Sort(tc.want)
		if !slices.Equal(tc.got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, tc.got, tc.want)
		}
	}
}

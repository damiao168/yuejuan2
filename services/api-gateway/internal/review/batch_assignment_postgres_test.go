package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

type batchAssignmentStatementCount struct{ statements int }

func (c *batchAssignmentStatementCount) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	switch strings.TrimSpace(strings.ToLower(data.SQL)) {
	case "begin", "commit", "rollback":
	default:
		c.statements++
	}
	return ctx
}

func (*batchAssignmentStatementCount) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {
}

func TestPostgresReviewBatchAssignmentHTTPUsesBoundedSQLAndSchoolScope(t *testing.T) {
	f := newSubjectAssignmentFixture(t)
	f.exec(`ALTER TABLE app_user ADD PRIMARY KEY(id);
CREATE TABLE seed_task (LIKE public.seed_task INCLUDING ALL);
CREATE TABLE audit_log (LIKE public.audit_log INCLUDING ALL)`)
	// 同校管理员兼任阅卷岗位时可以跨学科收件。管理者可导航到另一所学校，但只管理本校。
	assignee := f.actor("batch-school-admin-grader", f.school, []string{}, "grader", "school_admin")
	f.exec("UPDATE app_user SET display_name='fixture grader' WHERE id=$1", assignee)
	math, _ := f.segment("math")
	english, _ := f.segment("english")
	foreignSchool := uuid.NewString()
	foreign, _ := f.segment("math")
	f.exec("UPDATE exam SET school_id=$2 WHERE id=$1", foreign, foreignSchool)
	manager := auth.User{ID: f.manager, TenantID: f.tenant, Roles: []string{"school_admin"}, Permissions: []string{"review:manage"},
		DataScope: map[string]any{"school_admin": map[string]any{"scope": "school", "school_id": f.school}}}
	scope, err := auth.ResolveDeclaredAccessScope(manager)
	if err != nil {
		t.Fatal(err)
	}
	scope.SchoolIDs = append(scope.SchoolIDs, foreignSchool)
	scope.ExamIDs = append(scope.ExamIDs, foreign)

	config, err := pgx.ParseConfig(os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	var schema string
	if err := f.db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	config.RuntimeParams["search_path"] = schema
	var trace batchAssignmentStatementCount
	config.Tracer = &trace
	database := stdlib.OpenDB(*config)
	defer database.Close()
	database.SetMaxOpenConns(1)
	handler := NewHandler(NewPostgresStore(database), auth.NewPostgresStore(database), nil, nil)
	call := func(ids []string, revisions map[string]int64) *httptest.ResponseRecorder {
		t.Helper()
		trace.statements = 0
		body, err := json.Marshal(BatchAssignInput{AssignedTo: assignee, TaskIDs: ids, ExpectedRevisions: revisions})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/review-tasks/batch-assign", bytes.NewReader(body))
		req = req.WithContext(auth.WithAccessScope(auth.WithUser(ctx, manager), scope))
		response := httptest.NewRecorder()
		handler.BatchAssignTasks(response, req)
		return response
	}
	for _, size := range []int{2, 32} {
		ids, revisions := make([]string, 0, size), make(map[string]int64, size)
		for i := range size {
			exam := math
			if i%2 == 1 {
				exam = english
			}
			id := seedBatchAssignmentTask(f, exam, "pending")
			ids, revisions[id] = append(ids, id), 1
		}
		// 锁顺序与输入顺序不同，响应和请求仍必须一一对应。
		slices.Sort(ids)
		slices.Reverse(ids)
		rec := call(ids, revisions)
		var result struct{ Tasks []ReviewTask }
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil ||
			len(result.Tasks) != size || trace.statements != 6 {
			t.Fatalf("assignment of %d tasks used %d SQL statements, status=%d body=%s", size, trace.statements, rec.Code, rec.Body)
		}
		t.Logf("assigned %d tasks across two exams using %d HTTP-path SQL statements", size, trace.statements)
		for i, task := range result.Tasks {
			if task.ID != ids[i] || task.AssignedTo != assignee || task.Status != "assigned" || task.Revision != 2 {
				t.Fatalf("unexpected receipt %d: %+v", i, task)
			}
		}
	}

	localID := seedBatchAssignmentTask(f, math, "pending")
	foreignID := seedBatchAssignmentTask(f, foreign, "pending")
	completedID := seedBatchAssignmentTask(f, math, "completed")
	staleID := seedBatchAssignmentTask(f, english, "pending")
	f.exec("UPDATE review_task SET revision=2 WHERE id=$1", staleID)
	seedID := uuid.NewString()
	f.exec(`INSERT INTO seed_task (id,tenant_id,exam_id,question_id,grader_id,gold_paper_id,gold_version,
exam_question_snapshot_id,anonymous_code,source_image_url,reference_score,max_score,archetype_code)
VALUES ($1,$2,$3,gen_random_uuid(),$4,gen_random_uuid(),1,gen_random_uuid(),'seed','internal',0,1,'short_answer')`,
		seedID, f.tenant, math, assignee)
	for _, scenario := range []struct {
		name string
		id   string
		code string
		want int
	}{
		{"missing task", uuid.NewString(), "review_action_forbidden", http.StatusForbidden},
		{"other managed-navigation school", foreignID, "review_action_forbidden", http.StatusForbidden},
		{"seed path admission only", seedID, "review_resource_not_found", http.StatusNotFound},
		{"stale revision", staleID, "resource_version_conflict", http.StatusConflict},
		{"completed task", completedID, "invalid_review_transition", http.StatusConflict},
	} {
		rec := call([]string{localID, scenario.id}, map[string]int64{localID: 1, scenario.id: 1})
		if rec.Code != scenario.want || !strings.Contains(rec.Body.String(), scenario.code) {
			t.Fatalf("%s status=%d body=%s", scenario.name, rec.Code, rec.Body)
		}
	}
	if rec := call(nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty request status=%d body=%s", rec.Code, rec.Body)
	}

	// 让批量更新在写入阶段触发约束错误，验证前一条分派和成功审计也不会留下。
	f.exec(fmt.Sprintf(`ALTER TABLE review_task ADD CONSTRAINT fixture_reject_batch_assignment CHECK (id<>'%s'::uuid OR assigned_to IS NULL)`, staleID))
	if rec := call([]string{localID, staleID}, map[string]int64{localID: 1, staleID: 2}); rec.Code != http.StatusInternalServerError {
		t.Fatalf("late write failure status=%d body=%s", rec.Code, rec.Body)
	}
	var rows, audits int
	if err := f.db.QueryRowContext(t.Context(), `
SELECT (SELECT count(*) FROM review_task WHERE id=ANY($1::uuid[]) AND assigned_to IS NULL
          AND status=CASE WHEN id=$2::uuid THEN 'completed' ELSE 'pending' END
          AND revision=CASE WHEN id=$3::uuid THEN 2 ELSE 1 END),
       (SELECT count(*) FROM audit_log WHERE action='review.tasks_batch_assigned')
`, []string{localID, foreignID, completedID, staleID}, completedID, staleID).Scan(&rows, &audits); err != nil || rows != 4 || audits != 2 {
		t.Fatalf("rejected batch changed stored tasks or audit: tasks=%d audits=%d error=%v", rows, audits, err)
	}
}

func TestPostgresOverlappingReviewBatchAssignmentsCommitOneRevision(t *testing.T) {
	f := newSubjectAssignmentFixture(t)
	exam, _ := f.segment("math")
	store := NewPostgresStore(f.db)
	sharedA := seedBatchAssignmentTask(f, exam, "pending")
	sharedB := seedBatchAssignmentTask(f, exam, "pending")
	type result struct {
		privateID, assignee string
		err                 error
	}
	var inputs []BatchAssignInput
	for i, shared := range [][]string{{sharedA, sharedB}, {sharedB, sharedA}} {
		privateID := seedBatchAssignmentTask(f, exam, "pending")
		assignee := f.actor(fmt.Sprintf("grader-%d", i), f.school, []string{"math"}, "grader")
		inputs = append(inputs, BatchAssignInput{
			AssignedTo: assignee, TaskIDs: []string{privateID, shared[0], shared[1]},
			ExpectedRevisions: map[string]int64{privateID: 1, sharedA: 1, sharedB: 1},
		})
	}
	start := make(chan struct{})
	done := make(chan result, len(inputs))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// 两个管理请求都读了版本 1，两个共享任务的请求顺序相反。落后的请求连自己的独有任务也须回滚。
	for _, input := range inputs {
		go func() {
			<-start
			_, err := store.BatchAssignTasks(ctx, f.tenant, f.manager, input)
			done <- result{input.TaskIDs[0], input.AssignedTo, err}
		}()
	}
	close(start)
	winner, loser := <-done, <-done
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, ErrRevisionConflict) {
		t.Fatalf("expected one commit and one revision conflict: %v, %v", winner.err, loser.err)
	}
	for _, id := range []string{sharedA, sharedB, winner.privateID, loser.privateID} {
		task, err := store.GetTask(ctx, f.tenant, id)
		if err != nil {
			t.Fatal(err)
		}
		if id == loser.privateID {
			if task.AssignedTo != "" || task.Status != "pending" || task.Revision != 1 {
				t.Fatalf("losing request changed its private task: %+v", task)
			}
		} else if task.AssignedTo != winner.assignee || task.Status != "assigned" || task.Revision != 2 {
			t.Fatalf("winning request did not update its entire batch: %+v", task)
		}
	}
}

func seedBatchAssignmentTask(f *subjectAssignmentFixture, exam, status string) string {
	f.t.Helper()
	id := uuid.NewString()
	f.insert("review_task", map[string]any{
		"id": id, "tenant_id": f.tenant, "exam_id": exam, "question_id": uuid.NewString(), "question_no": "1",
		"answer_segment_id": uuid.NewString(), "submission_id": uuid.NewString(), "anonymous_code": "batch-fixture",
		"source": "manual_sample", "status": status, "created_by": f.manager,
	})
	return id
}

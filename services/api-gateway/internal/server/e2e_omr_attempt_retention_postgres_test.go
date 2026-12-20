package server

import (
	"maps"
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/grading"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestOMRCompletionReceiptAfterWorkerAttemptRetention(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	owner := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, owner, []string{"tenant_admin"})
	if err := e2eSeedWorkerAccounts(owner); err != nil {
		t.Fatal(err)
	}
	router := e2ePostgresRouter(panelRoleRLSPostgresDB(t, owner, dsn))
	admin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	const suffix = "omr-attempt-retention"
	fixture := e2eCreateStory056AcceptanceFixture(t, owner, router, admin, suffix, 1)
	e2eSeedStory056AcceptanceAnswersWithQuestionTypes(t, owner, fixture, suffix, 1, []string{"single_choice"})
	runID := e2eString(t, e2eStartStory056Run(t, router, admin, fixture.ExamID, suffix), "id")
	e2eEnableStory056AutoConfirmation(t, owner, fixture.TenantID, runID)
	item, first := e2eStory056ClaimSingleOMR(t, router, admin, runID, "page-processing")
	base := "/api/v1/internal/omr-runs/" + first.OMRRunID
	failure := grading.OMRFailureInput{TaskID: first.TaskID, LeaseToken: first.Token, ErrorCode: "synthetic_reader_timeout", Retryable: true}
	if got := e2ePostWorkerJSON(t, router, http.MethodPost, base+"/failure", admin, story056JSON(t, failure), http.StatusOK); got["task_status"] != workerruntime.StatusQueued {
		t.Fatalf("retryable OMR failure did not requeue the task: %v", got["task_status"])
	}
	// 提前结束夹具的退避时间，让同一 Worker 实例再领一次，前后只有租约不同。
	if _, err := owner.ExecContext(t.Context(), `UPDATE agent_worker_task SET not_before=now() WHERE tenant_id=$1 AND id=$2`, fixture.TenantID, first.TaskID); err != nil {
		t.Fatal(err)
	}
	winner := e2eClaimStory056OMRTasks(t, router, admin, 1, "page-processing", "single")[first.OMRRunID]
	if winner.TaskID != first.TaskID || winner.Token == "" || winner.Token == first.Token {
		t.Fatal("the second claim did not issue a new lease for the failed OMR task")
	}
	overlay := e2eCreateStory056Overlay(t, files.NewPostgresStore(owner), fixture, first.OMRRunID, 0)
	body := e2eStory056OMRResultPayload(t, winner, item, overlay, "synthetic-v1", []map[string]any{{"option": "A", "fill_ratio": .93}}, false)
	login := map[string]string{"tenant_code": "demo", "username": auditFixtureWorkerUsername, "password": e2ePassword, "client_type": "service"}
	worker := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", story056JSON(t, login), http.StatusOK), "access_token")
	headers := map[string]string{workerruntime.TaskIDHeader: winner.TaskID, workerruntime.TaskLeaseHeader: winner.Token,
		workerruntime.WorkerServiceHeader: "page-processing", workerruntime.WorkerInstanceIDHeader: "single"}
	post := func(input map[string]any, headers map[string]string, want int) map[string]any {
		t.Helper()
		return e2ePostJSON(t, router, http.MethodPost, base+"/result", worker, story056JSON(t, input), want, headers)
	}
	accepted := post(body, headers, http.StatusOK)
	if accepted["question_grade"] == nil {
		t.Fatal("the accepted OMR receipt is missing the awarded grade")
	}
	// 只平移运行时的时间，使真实失败和成功记录跨过 720 小时，保留首次响应、哈希和评分事实。
	for _, query := range []string{
		`UPDATE agent_worker_task SET started_at=started_at-interval '31 days', completed_at=completed_at-interval '31 days', lease_expires_at=lease_expires_at-interval '31 days' WHERE tenant_id=$1 AND id=$2`,
		`UPDATE agent_worker_task_attempt SET started_at=started_at-interval '31 days', completed_at=completed_at-interval '31 days' WHERE tenant_id=$1 AND task_id=$2`,
	} {
		if _, err := owner.ExecContext(t.Context(), query, fixture.TenantID, winner.TaskID); err != nil {
			t.Fatal(err)
		}
	}
	segment := e2eString(t, item, "answer_segment_id")
	facts := func() story056CompletedOMRFacts {
		return e2eStory056CompletedOMRFacts(t, owner, fixture.TenantID, winner.TaskID, winner.OMRRunID, segment, runID)
	}
	before := facts()
	if before.TaskStatus != workerruntime.StatusSucceeded || before.Answers != 1 || before.Candidates != 1 || before.Grades != 1 || before.Reviews != 0 {
		t.Fatalf("unexpected OMR scoring facts before retention: %+v", before)
	}
	// 连同行版本比对，能发现重复插入，也能发现把原成绩或审计更新成相同内容的写入。
	versions := func() (grade, audits string) {
		t.Helper()
		var completions, failures int
		err := owner.QueryRowContext(t.Context(), `SELECT
  (SELECT string_agg(g.id::text || '/' || g.xmin::text, ',' ORDER BY g.id) FROM question_grade g
   WHERE g.tenant_id=$1 AND g.answer_segment_id=$2 AND g.scoring_run_id=$3),
  string_agg(a.id::text || '/' || a.xmin::text, ',' ORDER BY a.id),
  count(*) FILTER (WHERE a.action='grading.omr_completed'), count(*) FILTER (WHERE a.action='grading.omr_failed')
FROM audit_log a WHERE a.tenant_id=$1 AND a.target_id=$4`, fixture.TenantID, segment, runID, winner.OMRRunID).Scan(&grade, &audits, &completions, &failures)
		if err != nil || completions != 1 || failures != 1 {
			t.Fatalf("OMR audit completions=%d failures=%d err=%v", completions, failures, err)
		}
		return grade, audits
	}
	gradeBefore, auditsBefore := versions()
	store := workerruntime.NewPostgresStore(maintenanceRLSFixturePool(t, owner, dsn))
	maintenance := db.WithTenantMaintenance(t.Context())
	ticks := make(chan time.Time, 1)
	ticks <- time.Now()
	close(ticks)
	deleted := 0
	workerruntime.RunAttemptRetention(maintenance, ticks, store.PruneSupersededAttempts, func(batch workerruntime.AttemptRetentionBatch, err error) {
		if err != nil {
			t.Fatal(err)
		}
		deleted += batch.Deleted
	})
	task, err := store.Get(maintenance, fixture.TenantID, winner.TaskID)
	if err != nil || deleted != 1 || len(task.Attempts) != 1 || task.Attempts[0].AttemptNo != 2 ||
		task.Attempts[0].Status != workerruntime.StatusSucceeded || task.Attempts[0].LeaseToken != winner.Token {
		t.Fatalf("retention did not remove only the failed first attempt: deleted=%d remaining=%d err=%v", deleted, len(task.Attempts), err)
	}
	if got := post(body, headers, http.StatusOK); !reflect.DeepEqual(got, accepted) {
		t.Fatal("replaying the successful lease after retention changed the original OMR response")
	}
	stale := maps.Clone(body)
	stale["lease_token"] = first.Token
	// 当前请求头配旧请求体由业务层拒绝；连请求头也使用旧租约时，路由守卫先行拒绝。
	conflict := post(stale, headers, http.StatusConflict)
	if conflict["error"].(map[string]any)["code"] != "omr_task_mismatch" {
		t.Fatal("stale body lease did not reach the OMR lease check")
	}
	oldHeaders := maps.Clone(headers)
	oldHeaders[workerruntime.TaskLeaseHeader] = first.Token
	forbidden := post(stale, oldHeaders, http.StatusForbidden)
	if forbidden["error"].(map[string]any)["code"] != "worker_scope_forbidden" {
		t.Fatal("stale request headers were not rejected by the worker scope guard")
	}
	gradeAfter, auditsAfter := versions()
	if facts() != before || gradeAfter != gradeBefore || auditsAfter != auditsBefore {
		t.Fatal("retention or replay changed the original OMR receipt, grading facts, or audit records")
	}
}

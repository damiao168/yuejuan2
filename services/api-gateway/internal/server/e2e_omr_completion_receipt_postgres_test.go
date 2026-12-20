package server

import (
	"database/sql"
	"maps"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/grading"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

func TestOMRCompletionReceiptWithPostgresTestDatabase(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)
	e2eActivatePostgresDemoUsers(t, db, []string{"tenant_admin"})
	router := e2ePostgresRouter(db)
	admin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	suffix := time.Now().UTC().Format("20060102150405.000000000")
	fixture := e2eCreateStory056AcceptanceFixture(t, db, router, admin, suffix, 2)
	e2eSeedStory056AcceptanceAnswersWithQuestionTypes(t, db, fixture, suffix, 2, []string{"single_choice"})
	runID := e2eString(t, e2eStartStory056Run(t, router, admin, fixture.ExamID, "omr-receipt-"+suffix), "id")
	detail := e2eGetJSON(t, router, "/api/v1/scoring-runs/"+runID, admin, http.StatusOK)
	items := e2eStory056RunItems(t, detail)
	leases := e2eClaimStory056OMRTasks(t, router, admin, 2, "page-processing", "receipt")
	if len(items) != 2 || len(leases) != 2 {
		t.Fatalf("unexpected item/lease counts: %d/%d", len(items), len(leases))
	}
	worker := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", story056JSON(t,
		map[string]string{"tenant_code": "demo", "username": auditFixtureWorkerUsername, "password": e2ePassword, "client_type": "service"}), http.StatusOK), "access_token")
	for i, name := range []string{"graded", "manual_review"} {
		t.Run(name, func(t *testing.T) {
			manual := name == "manual_review"
			item := items[i]
			omrID, segment := e2eString(t, item, "omr_run_id"), e2eString(t, item, "answer_segment_id")
			lease := leases[omrID]
			overlay := e2eCreateStory056Overlay(t, files.NewPostgresStore(db), fixture, omrID, i)
			body := e2eStory056OMRResultPayload(t, lease, item, overlay, "synthetic-v1", []map[string]any{{"option": "A", "fill_ratio": .93}}, manual)
			headers := map[string]string{workerruntime.TaskIDHeader: lease.TaskID, workerruntime.TaskLeaseHeader: lease.Token,
				workerruntime.WorkerServiceHeader: "page-processing", workerruntime.WorkerInstanceIDHeader: "receipt"}
			path := "/api/v1/internal/omr-runs/" + omrID + "/result"
			post := func(t *testing.T, input map[string]any, status int) map[string]any {
				t.Helper()
				return e2ePostJSON(t, router, http.MethodPost, path, worker, story056JSON(t, input), status, headers)
			}
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
					t.Fatal(err)
				}
			}
			facts := func() story056CompletedOMRFacts {
				return e2eStory056CompletedOMRFacts(t, db, fixture.TenantID, lease.TaskID, omrID, segment, runID)
			}
			audits := func(want int) {
				t.Helper()
				var count int
				if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM audit_log WHERE tenant_id=$1 AND target_id=$2 AND action='grading.omr_completed'`, fixture.TenantID, omrID).Scan(&count); err != nil || count != want {
					t.Fatalf("completion audits=%d want %d err=%v", count, want, err)
				}
			}
			if !manual {
				// 运行时 attempt 是事务中的最后一次写入，故障应连同成绩、答案、汇总和回执一起回滚。
				before := facts()
				exec(`CREATE FUNCTION reject_omr_receipt_attempt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'synthetic OMR attempt failure'; END $$`)
				exec(`CREATE TRIGGER reject_omr_receipt_attempt BEFORE UPDATE ON agent_worker_task_attempt
FOR EACH ROW WHEN (NEW.status='succeeded') EXECUTE FUNCTION reject_omr_receipt_attempt()`)
				post(t, body, http.StatusInternalServerError)
				if got := facts(); got != before {
					t.Fatalf("failed receipt changed facts: before=%+v after=%+v", before, got)
				}
				audits(0)
				exec(`DROP TRIGGER reject_omr_receipt_attempt ON agent_worker_task_attempt`)
			}
			var responses [2]map[string]any
			t.Run("concurrent", func(t *testing.T) {
				for i, label := range []string{"first", "second"} {
					t.Run(label, func(t *testing.T) {
						t.Parallel()
						responses[i] = post(t, body, http.StatusOK)
					})
				}
			})
			_, graded := responses[0]["question_grade"]
			accepted := facts()
			if !reflect.DeepEqual(responses[0], responses[1]) || graded == manual ||
				accepted.TaskStatus != "succeeded" || accepted.Candidates != 1 || accepted.Answers != 1 ||
				(manual && (accepted.Grades != 0 || accepted.Reviews != 1)) || (!manual && (accepted.Grades != 1 || accepted.Reviews != 0)) {
				t.Fatalf("concurrent receipts or facts differ: responses=%+v facts=%+v", responses, accepted)
			}
			exec(`UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, lease.TaskID)
			exec(`UPDATE file_asset SET deleted_at=now() WHERE id=$1`, overlay.ID)
			retry := maps.Clone(body)
			retry["duration_ms"] = 2
			if got := post(t, retry, http.StatusOK); !reflect.DeepEqual(got, responses[0]) {
				t.Fatalf("expired success replay changed response: %+v", got)
			}
			changed := maps.Clone(body)
			changed["thresholds"] = map[string]any{"marked_threshold": .88}
			post(t, changed, http.StatusConflict)
			changed = maps.Clone(body)
			changed["lease_token"] = uuid.NewString()
			post(t, changed, http.StatusConflict)
			wrong := maps.Clone(headers)
			wrong[workerruntime.WorkerInstanceIDHeader] = "other"
			e2ePostJSON(t, router, http.MethodPost, path, worker, story056JSON(t, body), http.StatusForbidden, wrong)
			if got := facts(); got != accepted {
				t.Fatalf("replay changed accepted facts: %+v", got)
			}
			// v1 只有识别输入。原版本没有存下自动成绩关联，转人工的未变更结果可以还原。
			setOMRLegacyReceipt(t, db, fixture.TenantID, lease.TaskID)
			if manual {
				if got := post(t, retry, http.StatusOK); !reflect.DeepEqual(got, responses[0]) {
					t.Fatalf("legacy manual receipt changed response: %+v", got)
				}
				post(t, changed, http.StatusConflict)
			} else {
				post(t, retry, http.StatusConflict)
				exec(`UPDATE agent_worker_task SET result=$2::jsonb,result_schema_version='omr-result-v2',result_payload_hash=$3 WHERE id=$1`, lease.TaskID, accepted.TaskResult, accepted.TaskHash)
			}
			// 走生产重识别命令，让旧候选和成绩失效。v2 仍返回原始投影，缺少快照的 v1 拒绝。
			if _, err := grading.NewPostgresStore(db).ReprocessCompletedOMR(t.Context(), fixture.TenantID, runID, omrID, fixture.AdminID); err != nil {
				t.Fatal(err)
			}
			if manual {
				post(t, retry, http.StatusConflict)
			} else if got := post(t, retry, http.StatusOK); !reflect.DeepEqual(got, responses[0]) {
				t.Fatalf("reprocessing changed original grade receipt: %+v", got)
			}
			audits(1)
		})
	}
}

func TestOMRCompletionRebindsPlatformWorkerTenantWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	owner := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, owner, []string{"tenant_admin"})
	worker := auth.LocalWorkerInput{Username: "omr_receipt_worker", Password: "SyntheticOMRReceipt321!", RoleCode: auth.RolePageProcessingWorker}
	if err := auth.NewPostgresStore(owner).ProvisionLocalWorkers(t.Context(), []auth.LocalWorkerInput{worker}); err != nil {
		t.Fatal(err)
	}

	// 管理员请求和平台 Worker 请求复用单连接业务池；回调必须按持久租约切换到考试租户。
	runtimeDB := panelRoleRLSPostgresDB(t, owner, dsn)
	router := e2ePostgresRLSRouter(runtimeDB, maintenanceRLSFixturePool(t, owner, dsn))
	adminToken := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	const suffix = "omr-tenant-rls"
	fixture := e2eCreateStory056AcceptanceFixture(t, owner, router, adminToken, suffix)
	e2eSeedStory056AcceptanceAnswersWithQuestionTypes(t, owner, fixture, suffix, 1, []string{"single_choice"})
	runID := e2eString(t, e2eStartStory056Run(t, router, adminToken, fixture.ExamID, suffix), "id")
	items := e2eStory056RunItems(t, e2eGetJSON(t, router, "/api/v1/scoring-runs/"+runID, adminToken, http.StatusOK))
	if len(items) != 1 {
		t.Fatalf("expected one OMR scoring item, got %d", len(items))
	}
	item := items[0]
	omrID, segmentID := e2eString(t, item, "omr_run_id"), e2eString(t, item, "answer_segment_id")

	login := story056JSON(t, map[string]string{"tenant_code": "platform", "username": worker.Username, "password": worker.Password, "client_type": "service"})
	workerToken := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", login, http.StatusOK), "access_token")
	claim := workerruntime.ClaimInput{
		QueueName: "page-processing", WorkerService: "page-processing", WorkerInstanceID: suffix,
		Limit: 1, LeaseSeconds: 300,
	}
	claimed := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/worker/tasks/claim", workerToken, story056JSON(t, claim), http.StatusOK)
	tasks, ok := claimed["tasks"].([]any)
	if !ok || len(tasks) != 1 {
		t.Fatalf("expected platform worker to claim one OMR task: %#v", claimed)
	}
	task, ok := tasks[0].(map[string]any)
	if !ok || task["task_type"] != "omr_extract" || task["source_id"] != omrID || task["tenant_id"] != fixture.TenantID || task["created_by"] != fixture.AdminID {
		t.Fatalf("claimed task did not retain the school scope and creator: %#v", tasks[0])
	}
	lease := story056WorkerLease{TaskID: e2eString(t, task, "id"), OMRRunID: omrID, Token: e2eString(t, task, "lease_token")}
	overlay := e2eCreateStory056Overlay(t, files.NewPostgresStore(owner), fixture, omrID, 0)
	body := story056JSON(t, e2eStory056OMRResultPayload(t, lease, item, overlay, "synthetic-v1", []map[string]any{{"option": "A", "fill_ratio": .93}}, false))
	headers := map[string]string{
		workerruntime.TaskIDHeader: lease.TaskID, workerruntime.TaskLeaseHeader: lease.Token,
		workerruntime.WorkerServiceHeader: claim.WorkerService, workerruntime.WorkerInstanceIDHeader: claim.WorkerInstanceID,
	}
	resultPath := "/api/v1/internal/omr-runs/" + omrID + "/result"
	e2eExpectStatus(t, router, http.MethodPost, resultPath, workerToken, body, http.StatusForbidden)
	completed := e2ePostJSON(t, router, http.MethodPost, resultPath, workerToken, body, http.StatusOK, headers)
	omr, ok := completed["omr_run"].(map[string]any)
	if !ok || omr["id"] != omrID || omr["tenant_id"] != fixture.TenantID || omr["status"] != "completed" || completed["question_grade"] == nil {
		t.Fatalf("completion did not return the school OMR run and grade: %#v", completed)
	}
	accepted := e2eStory056CompletedOMRFacts(t, owner, fixture.TenantID, lease.TaskID, omrID, segmentID, runID)
	if accepted.TaskStatus != workerruntime.StatusSucceeded || accepted.TaskHash == "" ||
		accepted.Candidates != 1 || accepted.Answers != 1 || accepted.Grades != 1 || accepted.Reviews != 0 {
		t.Fatalf("completion did not persist a single receipt, candidate, answer and grade: %+v", accepted)
	}
	if replay := e2ePostJSON(t, router, http.MethodPost, resultPath, workerToken, body, http.StatusOK, headers); !reflect.DeepEqual(replay, completed) {
		t.Fatalf("replayed OMR receipt changed the response: %#v", replay)
	}
	if replayed := e2eStory056CompletedOMRFacts(t, owner, fixture.TenantID, lease.TaskID, omrID, segmentID, runID); replayed != accepted {
		t.Fatalf("replayed OMR receipt changed persisted facts: before=%+v after=%+v", accepted, replayed)
	}

	// 用已知片段 ID 直接查答案，验证写入者沿用校内任务创建人，且回调作用域没有泄漏到平台或无租户查询。
	for _, scope := range []string{fixture.TenantID, auth.PlatformTenantID, "", fixture.TenantID} {
		var count int
		var recordedBy, answerText string
		err := runtimeDB.QueryRowContext(db.WithTenant(t.Context(), scope), `
SELECT count(*),COALESCE(min(recorded_by::text),''),COALESCE(min(answer_text),'')
FROM answer_segment_answer WHERE answer_segment_id=$1 AND source='omr'`, segmentID).Scan(&count, &recordedBy, &answerText)
		if err != nil {
			t.Fatalf("read OMR answer for scope %q: %v", scope, err)
		}
		if scope == fixture.TenantID && (count != 1 || recordedBy != task["created_by"] || answerText != "A") {
			t.Fatalf("school OMR answer lost the task creator or selection: rows=%d recorded_by=%q answer=%q", count, recordedBy, answerText)
		}
		if scope != fixture.TenantID && count != 0 {
			t.Fatalf("scope %q read %d school OMR answers", scope, count)
		}
	}
}

func setOMRLegacyReceipt(t *testing.T, db *sql.DB, tenant, taskID string) {
	t.Helper()
	task, err := workerruntime.NewPostgresStore(db).Get(t.Context(), tenant, taskID)
	if err != nil || task.ResultSchemaVersion != "omr-result-v2" {
		t.Fatalf("expected current receipt: task=%+v err=%v", task, err)
	}
	delete(task.Result, "response_json")
	const version = "omr-result-v1"
	hash, err := workerruntime.ResultPayloadHash(version, task.Result)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE agent_worker_task SET result=$2::jsonb,result_schema_version=$3,result_payload_hash=$4 WHERE id=$1`, taskID, story056JSON(t, task.Result), version, hash); err != nil {
		t.Fatal(err)
	}
}

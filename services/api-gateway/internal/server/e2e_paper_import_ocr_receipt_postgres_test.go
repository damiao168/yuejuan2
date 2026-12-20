package server

import (
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestPaperImportOCRReceiptWithPostgresTestDatabase(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	for _, branch := range []string{"parse", "formula"} {
		t.Run(branch, func(t *testing.T) {
			testPaperImportOCRReceipt(t, dsn, branch == "formula")
		})
	}
}

type paperImportReceiptFixture struct {
	Gate   paperApplyGateScenario
	Job    paper.PaperImportJob
	OCR    workerruntime.Task
	Router http.Handler
	Token  string
}

func newPaperImportReceiptFixture(t *testing.T, dsn string, formula bool) paperImportReceiptFixture {
	t.Helper()
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)
	ctx := t.Context()
	tenant, actor, exam, file := seedPaperImportReceiptExam(t, db)
	runtime := workerruntime.NewPostgresStore(db)
	gate := paperApplyGateScenario{Context: ctx, DB: db, Store: paper.NewPostgresStore(db), Runtime: runtime,
		TenantID: tenant, UserID: actor, ExamID: exam, PaperFileID: file}
	_, objects, job, claimed := e2eCreatePaperOCRRecovery(t, paperParseRecovery{Gate: gate})
	// 两个分支使用相同学科，只改变历史任务的策略快照，防止路由重新按学科推算下游。
	if formula {
		if _, err := db.ExecContext(ctx, `UPDATE paper_import_run SET recognition_policy_snapshot='{"subject_code":"mathematics","formula_enabled":true}',recognition_policy_hash=repeat('a',64) WHERE id=$1`, job.RunID); err != nil {
			t.Fatal(err)
		}
	}
	router := e2ePostgresRouterWithObjects(db, objects)
	worker := auth.LocalWorkerInput{Username: "paper_ocr_receipt_worker", Password: "SyntheticPaperReceipt321!", RoleCode: auth.RoleOCRWorker}
	if err := auth.NewPostgresStore(db).ProvisionLocalWorkers(ctx, []auth.LocalWorkerInput{worker}); err != nil {
		t.Fatal(err)
	}
	login := story056JSON(t, map[string]string{"tenant_code": "platform", "username": worker.Username, "password": worker.Password, "client_type": "service"})
	token := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", login, http.StatusOK), "access_token")
	return paperImportReceiptFixture{Gate: gate, Job: job, OCR: claimed[0], Router: router, Token: token}
}

func testPaperImportOCRReceipt(t *testing.T, dsn string, formula bool) {
	t.Helper()
	fixture := newPaperImportReceiptFixture(t, dsn, formula)
	ctx, db, tenant, runtime := t.Context(), fixture.Gate.DB, fixture.Gate.TenantID, fixture.Gate.Runtime
	job, task, router, token := fixture.Job, fixture.OCR, fixture.Router, fixture.Token
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	headers := map[string]string{workerruntime.TaskIDHeader: task.ID, workerruntime.TaskLeaseHeader: task.LeaseToken,
		workerruntime.WorkerServiceHeader: task.WorkerService, workerruntime.WorkerInstanceIDHeader: task.WorkerInstanceID}
	path := "/api/v1/internal/paper-imports/" + job.ID + "/ocr-result"
	input := paper.PaperImportOCRResult{TaskID: task.ID, LeaseToken: task.LeaseToken, DurationMS: 11,
		Blocks: []paper.PaperImportOCRBlock{
			{SourceID: job.Sources[0].ID, PageNo: 1, BlockID: "q", Text: "1. What is six times seven?", Confidence: .98},
			{SourceID: job.Sources[0].ID, PageNo: 1, BlockID: "a", Text: "42", Confidence: .99},
		},
	}
	post := func(t *testing.T, input paper.PaperImportOCRResult, status int) map[string]any {
		t.Helper()
		return e2ePostJSON(t, router, http.MethodPost, path, token, story056JSON(t, input), status, headers)
	}
	wrongBody := input
	wrongBody.LeaseToken = "another-lease"
	post(t, wrongBody, http.StatusForbidden)
	// 在下游任务入队时失败，来源更新、下游输入和 OCR 尝试必须一起撤回。
	exec(`CREATE FUNCTION reject_ocr_handoff() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'synthetic OCR handoff failure'; END $$`)
	exec(`CREATE TRIGGER reject_ocr_handoff BEFORE INSERT ON agent_worker_task
FOR EACH ROW WHEN (NEW.task_type IN ('paper_formula','paper_parse')) EXECUTE FUNCTION reject_ocr_handoff()`)
	post(t, input, http.StatusInternalServerError)
	assertProjection := func(wantSources, wantParse, wantFormula, wantAudit int) {
		t.Helper()
		var sources, parseInputs, formulaInputs, parseTasks, formulaTasks, audits int
		err := db.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM paper_import_source WHERE paper_import_id=$1 AND processing_status='processed'),
 (SELECT count(*) FROM paper_import_parse_input WHERE run_id=$2),
 (SELECT count(*) FROM paper_import_formula_input WHERE run_id=$2),
 (SELECT count(*) FROM agent_worker_task WHERE paper_import_run_id=$2 AND task_type='paper_parse'),
 (SELECT count(*) FROM agent_worker_task WHERE paper_import_run_id=$2 AND task_type='paper_formula'),
 (SELECT count(*) FROM audit_log WHERE tenant_id=$3 AND target_id=$1 AND action='paper.import_ocr_completed')`,
			job.ID, job.RunID, tenant).Scan(&sources, &parseInputs, &formulaInputs, &parseTasks, &formulaTasks, &audits)
		if err != nil || sources != wantSources || parseInputs != wantParse || parseTasks != wantParse ||
			formulaInputs != wantFormula || formulaTasks != wantFormula || audits != wantAudit {
			t.Fatalf("sources=%d parse=%d/%d formula=%d/%d audits=%d err=%v", sources, parseInputs, parseTasks, formulaInputs, formulaTasks, audits, err)
		}
	}
	assertProjection(0, 0, 0, 0)
	rolledBack, err := runtime.Get(ctx, tenant, task.ID)
	if err != nil || rolledBack.Status != workerruntime.StatusLeased || rolledBack.LeaseToken != input.LeaseToken ||
		len(rolledBack.Attempts) != 1 || rolledBack.Attempts[0].CompletedAt != nil {
		t.Fatalf("failed handoff consumed OCR attempt: %+v %v", rolledBack, err)
	}
	exec(`DROP TRIGGER reject_ocr_handoff ON agent_worker_task`)
	receipts := make([]map[string]any, 2)
	t.Run("simultaneous submissions", func(t *testing.T) {
		for i := range receipts {
			t.Run(string(rune('A'+i)), func(t *testing.T) {
				t.Parallel()
				receipts[i] = post(t, input, http.StatusAccepted)
			})
		}
	})
	if !reflect.DeepEqual(receipts[0], receipts[1]) || receipts[0]["formula_queued"] != formula || receipts[0]["parse_queued"] != !formula ||
		receipts[0]["import"].(map[string]any)["id"] != job.ID {
		t.Fatalf("unexpected OCR responses: %+v", receipts)
	}
	// 首次成功后导入详情已变化、租约已过期。回放仍返回早先快照，耗时允许不同。
	exec(`UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, task.ID)
	exec(`UPDATE paper_import_job SET status='review_required' WHERE id=$1`, job.ID)
	replay := input
	replay.DurationMS++
	if got := post(t, replay, http.StatusAccepted); !reflect.DeepEqual(got, receipts[0]) {
		t.Fatalf("replay lost initial response: got %+v want %+v", got, receipts[0])
	}
	other := maps.Clone(headers)
	other[workerruntime.WorkerInstanceIDHeader] = "other-worker"
	e2ePostJSON(t, router, http.MethodPost, path, token, story056JSON(t, replay), http.StatusForbidden, other)
	changed := replay
	changed.Blocks = slices.Clone(replay.Blocks)
	slices.Reverse(changed.Blocks)
	post(t, changed, http.StatusConflict)
	saved, err := runtime.Get(ctx, tenant, task.ID)
	if err != nil || saved.ResultSchemaVersion != "paper-import-ocr-result-v4" || saved.DurationMS != input.DurationMS ||
		saved.Revision != rolledBack.Revision+1 || saved.Status != workerruntime.StatusSucceeded || saved.Result["lease_token"] != nil {
		t.Fatalf("OCR receipt replaced or incomplete: %+v %v", saved, err)
	}
	// v3 未保存首次 HTTP 响应，当前已变更的导入详情不能当成旧回执返回。
	exec(`UPDATE agent_worker_task SET result_schema_version='paper-import-ocr-result-v3',result=$2::jsonb WHERE id=$1`, task.ID, story056JSON(t, input))
	post(t, replay, http.StatusConflict)
	if formula {
		assertProjection(1, 0, 1, 1)
	} else {
		assertProjection(1, 1, 0, 1)
	}
}

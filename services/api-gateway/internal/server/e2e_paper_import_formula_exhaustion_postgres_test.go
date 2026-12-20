package server

import (
	"database/sql"
	"os"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestPaperImportFormulaExhaustionWithPostgresTestDatabase(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	workerDB := maintenanceRLSFixturePool(t, admin, dsn)
	for _, test := range []struct {
		status   string
		terminal bool
	}{
		{status: "pending"},
		{status: "running"},
		{status: "succeeded", terminal: true},
		{status: "review_required", terminal: true},
		{status: "failed", terminal: true},
	} {
		t.Run(test.status, func(t *testing.T) {
			job := queuePaperFormulaForExhaustion(t, admin)
			workerCtx := db.WithTenantMaintenance(t.Context())
			store := paper.NewPostgresStore(workerDB)
			runtime := workerruntime.NewPostgresStore(workerDB)
			claim := workerruntime.ClaimInput{QueueName: "paper-formula", WorkerService: "ocr-worker",
				WorkerInstanceID: "paper-formula-exhaustion", Limit: 1, LeaseSeconds: 300}
			claimAndExpire := func(wantAttempt int) workerruntime.Task {
				t.Helper()
				tasks, err := runtime.ClaimAcrossTenants(workerCtx, "", claim)
				if err != nil || len(tasks) != 1 || tasks[0].SourceID != job.ID || tasks[0].AttemptCount != wantAttempt {
					t.Fatalf("expected formula attempt %d for %s: tasks=%d err=%v", wantAttempt, job.ID, len(tasks), err)
				}
				bookmarkExec(t, admin, `UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, tasks[0].ID)
				return tasks[0]
			}
			// 用已留痕的结果模拟历史终态，恢复遇到状态不一致时也不能覆盖已提交的公式证据。
			if test.terminal {
				bookmarkExec(t, admin, `UPDATE paper_import_formula_input
SET status=$2,result='{"fixture":"retained"}'::jsonb,completed_at='2020-01-01 00:00:00+00' WHERE run_id=$1`, job.RunID, test.status)
			} else if test.status == "running" {
				bookmarkExec(t, admin, `UPDATE paper_import_formula_input SET status='running' WHERE run_id=$1`, job.RunID)
			}
			first := claimAndExpire(1)
			before := readPaperFormulaExhaustionState(t, admin, job.RunID, first.ID)
			if before.formula != test.status || before.job != "processing" || before.task != "leased" {
				t.Fatalf("unexpected pre-recovery state: %+v", before)
			}
			if worked, err := store.ReconcileExpiredPaperImportTask(workerCtx); worked || err != nil {
				t.Fatalf("recovery finalized an expired lease with an attempt still available: worked=%t err=%v", worked, err)
			}
			if available := readPaperFormulaExhaustionState(t, admin, job.RunID, first.ID); available != before {
				t.Fatalf("retryable lease changed business state: before=%+v after=%+v", before, available)
			}
			last := claimAndExpire(2)
			if worked, err := store.ReconcileExpiredPaperImportTask(workerCtx); !worked || err != nil {
				t.Fatalf("recovery did not settle an exhausted formula lease: worked=%t err=%v", worked, err)
			}
			after := readPaperFormulaExhaustionState(t, admin, job.RunID, last.ID)
			if after.job != "failed" || after.run != "failed" || after.source != "failed" ||
				after.task != "dead_letter" || after.attempt != "lease_expired" {
				t.Fatalf("incomplete recovery: %+v", after)
			}
			if test.terminal {
				if after.formula != before.formula || after.result != before.result || after.finished != before.finished {
					t.Fatalf("recovery overwrote terminal formula evidence: before=%+v after=%+v", before, after)
				}
			} else if after.formula != "failed" || !after.failureReceipt || after.finished == "" {
				t.Fatalf("exhaustion left stale formula input: %+v", after)
			}
			loaded, err := store.GetPaperImport(db.WithTenant(t.Context(), job.TenantID), job.TenantID, job.ID)
			if err != nil || loaded.Status != "failed" || loaded.FormulaStatus != after.formula {
				t.Fatalf("job view missed the persisted formula state: job=%+v err=%v", loaded, err)
			}
			if worked, err := store.ReconcileExpiredPaperImportTask(workerCtx); worked || err != nil {
				t.Fatalf("recovery was not idempotent: worked=%t err=%v", worked, err)
			}
			if repeated := readPaperFormulaExhaustionState(t, admin, job.RunID, last.ID); repeated != after {
				t.Fatalf("repeat recovery rewrote terminal state: before=%+v after=%+v", after, repeated)
			}
		})
	}
}

func queuePaperFormulaForExhaustion(t *testing.T, admin *sql.DB) paper.PaperImportJob {
	t.Helper()
	tenant, actor, exam, file := seedPaperImportReceiptExam(t, admin)
	gate := paperApplyGateScenario{Context: t.Context(), DB: admin, Store: paper.NewPostgresStore(admin),
		Runtime: workerruntime.NewPostgresStore(admin), TenantID: tenant, UserID: actor, ExamID: exam, PaperFileID: file}
	_, _, job, claimed := e2eCreatePaperOCRRecovery(t, paperParseRecovery{Gate: gate})
	bookmarkExec(t, admin, `UPDATE paper_import_run
SET recognition_policy_snapshot='{"subject_code":"mathematics","formula_enabled":true}',recognition_policy_hash=repeat('a',64)
WHERE id=$1`, job.RunID)
	block := paper.PaperImportOCRBlock{SourceID: job.Sources[0].ID, PageNo: 1, BlockID: "q", Text: "1. What is 6 x 7?", Confidence: .99}
	receipt, applied, err := gate.Store.CompletePaperImportOCR(t.Context(), tenant, job.ID,
		paper.PaperImportOCRResult{TaskID: claimed[0].ID, LeaseToken: claimed[0].LeaseToken, Blocks: []paper.PaperImportOCRBlock{block}},
		paper.PaperImportParseRequest{Documents: []paper.PaperImportParseDocument{
			{SourceID: block.SourceID, FileAssetID: file, RoleHint: "question", Content: block.Text, Blocks: []paper.PaperImportOCRBlock{block}},
		}})
	if err != nil || !applied || !receipt.FormulaQueued || receipt.ParseQueued {
		t.Fatalf("could not create a formula-stage input via OCR: %+v applied=%t err=%v", receipt, applied, err)
	}
	return job
}

type paperFormulaExhaustionState struct {
	formula, job, run, source, task, attempt string
	result, finished                         string
	failureReceipt                           bool
}

func readPaperFormulaExhaustionState(t *testing.T, admin *sql.DB, runID, taskID string) paperFormulaExhaustionState {
	t.Helper()
	var state paperFormulaExhaustionState
	err := admin.QueryRowContext(t.Context(), `SELECT f.status,j.status,r.status,s.processing_status,t.status,a.status,
COALESCE(f.result::text,''),COALESCE(f.completed_at::text,''),
COALESCE(f.result->>'error_code'='lease_expired' AND f.result->'error_detail'->>'reason'='max_attempts_exhausted',false)
FROM paper_import_formula_input f
JOIN paper_import_run r ON r.tenant_id=f.tenant_id AND r.id=f.run_id
JOIN paper_import_job j ON j.tenant_id=r.tenant_id AND j.id=r.paper_import_id
JOIN paper_import_source s ON s.tenant_id=j.tenant_id AND s.paper_import_id=j.id AND s.deleted_at IS NULL
JOIN agent_worker_task t ON t.tenant_id=r.tenant_id AND t.paper_import_run_id=r.id AND t.id=$2
JOIN agent_worker_task_attempt a ON a.tenant_id=t.tenant_id AND a.task_id=t.id AND a.attempt_no=t.attempt_count
WHERE f.run_id=$1`, runID, taskID).Scan(&state.formula, &state.job, &state.run, &state.source,
		&state.task, &state.attempt, &state.result, &state.finished, &state.failureReceipt)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

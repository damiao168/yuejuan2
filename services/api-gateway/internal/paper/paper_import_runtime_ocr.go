package paper

// 文字识别完成与公式/解析分流共用调用方事务，沿用已冻结的识别策略。

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const paperImportOCRReceiptVersion = "paper-import-ocr-result-v4"

// CompletePaperImportOCR 将实际排队阶段和首次响应同识别块一起写入回执。只有首次受理才返回 applied=true。
func (s *PostgresStore) CompletePaperImportOCR(ctx context.Context, tenantID, importID string, input PaperImportOCRResult, parseInput PaperImportParseRequest) (PaperImportOCRReceipt, bool, error) {
	var receipt PaperImportOCRReceipt
	if input.TaskID == "" || input.LeaseToken == "" || input.DurationMS < 0 || len(input.Blocks) == 0 {
		return receipt, false, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return receipt, false, err
	}
	defer tx.Rollback()
	runID, generation, _, status, err := paperImportRunForUpdate(ctx, tx, tenantID, importID)
	if err != nil {
		return receipt, false, err
	}
	if err = validatePaperImportStageBinding(ctx, tx, tenantID, input.TaskID, runID, generation, paperImportTaskStage{taskType: "ocr", sourceType: "paper_import_job", sourceID: importID}); err != nil {
		return receipt, false, err
	}
	task, err := workerruntime.LockTaskForCompletionInTx(ctx, tx, tenantID, input.TaskID, input.LeaseToken)
	if err != nil {
		return receipt, false, err
	}
	if task.QueueName != "ocr" {
		return receipt, false, ErrConflict
	}
	applied := task.Status != workerruntime.StatusSucceeded
	var snapshot string
	if applied {
		if status != "processing" {
			return receipt, false, ErrConflict
		}
		receipt, err = applyPaperImportOCRInTx(ctx, tx, task, parseInput)
		if err != nil {
			return PaperImportOCRReceipt{}, false, err
		}
		raw, err := json.Marshal(receipt)
		if err != nil {
			return PaperImportOCRReceipt{}, false, err
		}
		snapshot = string(raw)
	} else {
		// v3 只保存识别块和租约，缺少首次作业详情。后续状态不能冒充当时的 HTTP 响应。
		snapshot, _ = task.Result["response_json"].(string)
		if task.ResultSchemaVersion != paperImportOCRReceiptVersion || json.Unmarshal([]byte(snapshot), &receipt) != nil ||
			receipt.Import.ID != importID || receipt.Import.TenantID != tenantID || receipt.Import.RunID != runID ||
			receipt.Import.Generation != generation || receipt.ParseQueued == receipt.FormulaQueued {
			return PaperImportOCRReceipt{}, false, workerruntime.ErrConflict
		}
	}
	// 指纹包含请求中有序的全部识别块和冻结响应，耗时不参与比较。首次写入在排队后再验租约，失效会整体回滚。
	_, err = workerruntime.CompleteTaskInTx(ctx, tx, tenantID, input.TaskID, workerruntime.CompleteInput{
		LeaseToken: input.LeaseToken, DurationMS: input.DurationMS, ResultSchemaVersion: paperImportOCRReceiptVersion,
		Result: map[string]any{"blocks": input.Blocks, "response_json": snapshot},
	})
	if err != nil {
		return PaperImportOCRReceipt{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return PaperImportOCRReceipt{}, false, err
	}
	return receipt, applied, nil
}

func applyPaperImportOCRInTx(ctx context.Context, tx *sql.Tx, task workerruntime.Task, parseInput PaperImportParseRequest) (PaperImportOCRReceipt, error) {
	var receipt PaperImportOCRReceipt
	if len(parseInput.Documents) == 0 {
		return receipt, ErrInvalidInput
	}
	job, err := getPaperImportDetailsInTx(ctx, tx, task.TenantID, task.SourceID)
	if err != nil {
		return receipt, err
	}
	var policyJSON []byte
	if err = tx.QueryRowContext(ctx, `SELECT recognition_policy_snapshot FROM paper_import_run WHERE tenant_id=$1 AND id=$2::uuid`, job.TenantID, job.RunID).Scan(&policyJSON); err != nil {
		return receipt, err
	}
	var policy PaperRecognitionPolicy
	if json.Unmarshal(policyJSON, &policy) != nil {
		return receipt, ErrInvalidInput
	}
	pagesJSON, err := json.Marshal(task.Payload["pages"])
	if err != nil || json.Unmarshal(pagesJSON, &parseInput.Pages) != nil || len(parseInput.Pages) == 0 {
		return receipt, ErrInvalidInput
	}
	if err = validatePaperImportParseSources(job.Sources, parseInput); err != nil {
		return receipt, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE paper_import_source SET processing_status='processed',updated_at=now() WHERE tenant_id=$1 AND paper_import_id=$2::uuid AND deleted_at IS NULL`, job.TenantID, job.ID); err != nil {
		return receipt, err
	}
	if policy.FormulaEnabled {
		err = queuePaperImportFormulaInTx(ctx, tx, job, parseInput, policy, policyJSON)
	} else {
		err = queuePaperImportParseInTx(ctx, tx, job.TenantID, job, job.CreatedBy, parseInput)
	}
	return PaperImportOCRReceipt{Import: job, FormulaQueued: policy.FormulaEnabled, ParseQueued: !policy.FormulaEnabled}, err
}

func queuePaperImportFormulaInTx(ctx context.Context, tx *sql.Tx, job PaperImportJob, parseInput PaperImportParseRequest, policy PaperRecognitionPolicy, policyJSON []byte) error {
	documents, _ := json.Marshal(parseInput.Documents)
	issues, _ := json.Marshal(parseInput.ExtraIssues)
	pagesJSON, _ := json.Marshal(parseInput.Pages)
	inputHash := contentHash(pagesJSON, documents, issues, policyJSON)
	var formulaInputID string
	if err := tx.QueryRowContext(ctx, `INSERT INTO paper_import_formula_input(tenant_id,paper_import_id,run_id,generation,source_revision,policy_hash,pages,documents,extra_issues,created_by)
VALUES($1,$2::uuid,$3::uuid,$4,$5,$6,$7::jsonb,$8::jsonb,$9::jsonb,$10::uuid)
ON CONFLICT(tenant_id,run_id) DO UPDATE SET policy_hash=EXCLUDED.policy_hash
RETURNING id::text`, job.TenantID, job.ID, job.RunID, job.Generation, job.SourceRevision, job.RecognitionPolicyHash, pagesJSON, documents, issues, job.CreatedBy).Scan(&formulaInputID); err != nil {
		return err
	}
	// 历史考试继续携带当时保存的策略和哈希。新增策略字段不得改写已经排队的证据输入。
	formulaPayload, err := json.Marshal(map[string]any{"paper_import_id": job.ID, "exam_id": job.ExamID, "formula_input_id": formulaInputID, "run_id": job.RunID, "generation": job.Generation, "source_revision": job.SourceRevision, "subject_code": policy.SubjectCode, "recognition_policy": json.RawMessage(policyJSON), "pages": parseInput.Pages, "input_hash": inputHash})
	if err != nil {
		return err
	}
	key := fmt.Sprintf("paper-import:%s:g:%d:formula:%s", job.ID, job.Generation, inputHash)
	if _, err := tx.ExecContext(ctx, `INSERT INTO agent_worker_task(tenant_id,task_type,queue_name,source_type,source_id,priority,payload,payload_schema_version,idempotency_key,dedupe_key,max_attempts,retry_backoff_seconds,created_by,paper_import_run_id,paper_import_generation,task_protocol_version)
VALUES($1,'paper_formula','paper-formula','paper_import_job',$2::uuid,58,$3,'paper-import-formula-v2',$4,$4,2,30,$5::uuid,$6::uuid,$7,2)
ON CONFLICT(tenant_id,task_type,idempotency_key) DO NOTHING`, job.TenantID, job.ID, formulaPayload, key, job.CreatedBy, job.RunID, job.Generation); err != nil {
		return err
	}
	return nil
}

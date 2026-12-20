package paper

// 公式完成、合并与解析排队共用一份事务；证据校验失败必须整体回滚。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

// CompletePaperImportFormula 在同一事务合并公式证据、交接解析任务和记录租约回执。返回值区分首次提交和重放。
func (s *PostgresStore) CompletePaperImportFormula(ctx context.Context, tenantID, importID string, input PaperImportFormulaResult) (bool, error) {
	if input.TaskID == "" || input.LeaseToken == "" || input.DurationMS < 0 {
		return false, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	runID, generation, _, status, err := paperImportRunForUpdate(ctx, tx, tenantID, importID)
	if err != nil {
		return false, err
	}
	if err = validatePaperImportStageBinding(ctx, tx, tenantID, input.TaskID, runID, generation, paperImportTaskStage{taskType: "paper_formula", sourceType: "paper_import_job", sourceID: importID}); err != nil {
		return false, err
	}
	task, err := workerruntime.LockTaskForCompletionInTx(ctx, tx, tenantID, input.TaskID, input.LeaseToken)
	if err != nil {
		return false, err
	}
	inputID, _ := task.Payload["formula_input_id"].(string)
	if task.QueueName != "paper-formula" || !db.IsCanonicalUUID(inputID) {
		return false, ErrConflict
	}
	const version = "paper-import-formula-result-v3"
	completion := workerruntime.CompleteInput{LeaseToken: input.LeaseToken, DurationMS: input.DurationMS, ResultSchemaVersion: version,
		Result: map[string]any{"formula_input_id": inputID, "regions": input.Regions}}
	applied := task.Status != workerruntime.StatusSucceeded
	if applied {
		if status != "processing" {
			return false, ErrConflict
		}
		if err = applyPaperImportFormulaInTx(ctx, tx, tenantID, importID, runID, inputID, input); err != nil {
			return false, err
		}
	} else {
		switch task.ResultSchemaVersion {
		case "paper-import-formula-result-v2":
			// v2 把首次耗时也计入指纹。用已保存的耗时重建旧正文，仍然核对全部区域及顺序。
			input.DurationMS = task.DurationMS
			completion.ResultSchemaVersion = task.ResultSchemaVersion
			completion.Result = mapFromJSON(input)
		case version:
			// 当前回执只绑定公式输入及有序区域。
		default:
			return false, workerruntime.ErrConflict
		}
		if err = confirmPaperImportFormulaProjection(ctx, tx, task, runID, inputID, input.Regions); err != nil {
			return false, err
		}
	}
	// 下游排队后再检查数据库租约时间。租约失效或尝试记录写入失败会撤回整个交接。
	if _, err = workerruntime.CompleteTaskInTx(ctx, tx, tenantID, input.TaskID, completion); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return applied, nil
}

// 旧网关允许通用完成入口。只有业务输入中也留有同一任务的公式证据，才证明解析交接已经提交。
func confirmPaperImportFormulaProjection(ctx context.Context, tx *sql.Tx, task workerruntime.Task, runID, inputID string, regions []PaperImportFormulaRegion) error {
	raw, err := json.Marshal(regions)
	if err != nil {
		return ErrInvalidInput
	}
	var projected bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM paper_import_formula_input
WHERE tenant_id=$1 AND paper_import_id=$2::uuid AND run_id=$3::uuid AND id=$4::uuid
AND status IN ('succeeded','review_required') AND completed_at IS NOT NULL AND result->>'task_id'=$5 AND result->'regions'=$6::jsonb)`,
		task.TenantID, task.SourceID, runID, inputID, task.ID, raw).Scan(&projected)
	if err == nil && !projected {
		return workerruntime.ErrConflict
	}
	return err
}

func applyPaperImportFormulaInTx(ctx context.Context, tx *sql.Tx, tenantID, importID, runID, inputID string, input PaperImportFormulaResult) error {
	var pagesJSON, documentsJSON, issuesJSON []byte
	err := tx.QueryRowContext(ctx, `SELECT pages,documents,extra_issues FROM paper_import_formula_input
WHERE tenant_id=$1 AND paper_import_id=$2::uuid AND run_id=$3::uuid AND id=$4::uuid AND status IN ('pending','running') FOR UPDATE`,
		tenantID, importID, runID, inputID).Scan(&pagesJSON, &documentsJSON, &issuesJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	var parseInput PaperImportParseRequest
	if json.Unmarshal(pagesJSON, &parseInput.Pages) != nil || json.Unmarshal(documentsJSON, &parseInput.Documents) != nil || json.Unmarshal(issuesJSON, &parseInput.ExtraIssues) != nil {
		return ErrInvalidInput
	}
	if !validPaperFormulaResult(parseInput.Documents, input.Regions) {
		return ErrInvalidInput
	}
	parseInput = mergePaperFormulaResult(parseInput, input.Regions)
	resultJSON, err := json.Marshal(map[string]any{"task_id": input.TaskID, "duration_ms": input.DurationMS, "regions": input.Regions})
	if err != nil {
		return ErrInvalidInput
	}
	formulaStatus := "succeeded"
	for _, region := range input.Regions {
		if region.Status != "accepted" {
			formulaStatus = "review_required"
			break
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE paper_import_formula_input SET result=$4::jsonb,status=$5,completed_at=now() WHERE tenant_id=$1 AND paper_import_id=$2::uuid AND run_id=$3::uuid`, tenantID, importID, runID, resultJSON, formulaStatus); err != nil {
		return err
	}
	job, err := getPaperImportInTx(ctx, tx, tenantID, importID)
	if err != nil {
		return err
	}
	return queuePaperImportParseInTx(ctx, tx, tenantID, job, job.CreatedBy, parseInput)
}

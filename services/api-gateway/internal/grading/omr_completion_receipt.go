package grading

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const omrReceiptSchema = "omr-result-v2"

type omrResultResponse struct {
	Run   OMRRun         `json:"omr_run"`
	Grade *QuestionGrade `json:"question_grade,omitempty"`
}

func lockOMRCompletionTask(ctx context.Context, tx *sql.Tx, tenantID, runID string, input OMRResultInput) (workerruntime.Task, error) {
	task, err := workerruntime.LockTaskForCompletionInTx(ctx, tx, tenantID, input.TaskID, input.LeaseToken)
	if err != nil {
		return workerruntime.Task{}, err
	}
	if task.SourceType != "omr_run" || task.SourceID != runID {
		return workerruntime.Task{}, workerruntime.ErrConflict
	}
	if capability, ok := workerruntime.TaskCapabilityFromContext(ctx); ok &&
		(capability.TenantID != tenantID || capability.ID != task.ID || capability.SourceID != task.SourceID || capability.SourceType != task.SourceType ||
			capability.LeaseToken != task.LeaseToken || capability.AttemptCount != task.AttemptCount ||
			capability.WorkerService != task.WorkerService || capability.WorkerInstanceID != task.WorkerInstanceID) {
		return workerruntime.Task{}, workerruntime.ErrLeaseMismatch
	}
	return task, nil
}

func saveOMRReceipt(ctx context.Context, tx *sql.Tx, task workerruntime.Task, input OMRResultInput, run OMRRun, grade *QuestionGrade) error {
	response, err := json.Marshal(omrResultResponse{Run: run, Grade: grade})
	if err != nil {
		return err
	}
	// 校准查询仍读取顶层识别证据。把首次响应序列化一次，重试可用同一份字节核对历史哈希。
	result := omrRuntimeResult(task.SourceID, input)
	result["response_json"] = string(response)
	_, err = workerruntime.CompleteTaskInTx(ctx, tx, task.TenantID, task.ID, workerruntime.CompleteInput{
		LeaseToken: input.LeaseToken, ResultSchemaVersion: omrReceiptSchema, Result: result, DurationMS: input.DurationMS,
	})
	return err
}

func replayOMRReceipt(ctx context.Context, tx *sql.Tx, task workerruntime.Task, input OMRResultInput) (OMRRun, *QuestionGrade, error) {
	if task.Status != workerruntime.StatusSucceeded {
		return OMRRun{}, nil, workerruntime.ErrInvalidTransition
	}
	result := omrRuntimeResult(task.SourceID, input)
	responseJSON, hasSnapshot := task.Result["response_json"].(string)
	switch task.ResultSchemaVersion {
	case omrReceiptSchema:
		if !hasSnapshot || responseJSON == "" {
			return OMRRun{}, nil, workerruntime.ErrConflict
		}
		result["response_json"] = responseJSON
	case "omr-result-v1":
		// 旧回执只保存识别输入，先核对原始哈希，再判断能否还原原响应。
	default:
		return OMRRun{}, nil, workerruntime.ErrConflict
	}
	if _, err := workerruntime.CompleteTaskInTx(ctx, tx, task.TenantID, task.ID, workerruntime.CompleteInput{
		LeaseToken: input.LeaseToken, ResultSchemaVersion: task.ResultSchemaVersion, Result: result, DurationMS: input.DurationMS,
	}); err != nil {
		return OMRRun{}, nil, err
	}
	if task.ResultSchemaVersion == "omr-result-v1" {
		// v1 的完成写入同时设置 completed_at 和 updated_at。只有原版本的行未经后续更新，才能用它恢复首次响应。
		run, err := scanOMRRun(tx.QueryRowContext(ctx, omrRunQuery+` AND o.status='completed' AND o.updated_at=o.completed_at AND o.result_version=$3`, task.TenantID, task.SourceID, input.ResultVersion))
		if errors.Is(err, ErrNotFound) {
			return OMRRun{}, nil, workerruntime.ErrConflict
		}
		if err != nil {
			return OMRRun{}, nil, err
		}
		// v1 未存成绩 ID。只认旧协议明确转人工的条件；后来增加的质量门槛无法证明旧代码没有返回成绩。
		if run.AutoConfirmEligible && !input.NeedsHumanReview && input.Confidence >= run.AutoConfirmMinConfidence &&
			(input.Decision == "selected" || input.Decision == "blank") {
			return OMRRun{}, nil, workerruntime.ErrConflict
		}
		return run, nil, nil
	}
	var response omrResultResponse
	if json.Unmarshal([]byte(responseJSON), &response) != nil || response.Run.ID != task.SourceID ||
		response.Run.TenantID != task.TenantID || response.Run.RuntimeTaskID != task.ID || response.Run.Status != "completed" {
		return OMRRun{}, nil, workerruntime.ErrConflict
	}
	return response.Run, response.Grade, nil
}

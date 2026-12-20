package ocr

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const RuntimeResultSchema = "ocr-result.v1"
const runtimeResultReceiptSchema = "ocr-result.v2"

// RuntimeResult 是映射到 Worker Runtime 的标准来源结果。
// 保持结构精简且由来源事实生成，使重试比较保持确定性。
func RuntimeResult(task Task) map[string]any {
	return map[string]any{
		"ocr_task_id":   task.ID,
		"result_count":  task.ResultCount,
		"model_version": task.ModelVersion,
		"config_hash":   task.ConfigHash,
		"input_hash":    task.InputHash,
	}
}

func runtimeCreateInput(task Task, sourceFileAssetIDs ...string) workerruntime.CreateTaskInput {
	pages := make([]any, 0, len(sourceFileAssetIDs))
	for _, fileAssetID := range sourceFileAssetIDs {
		pages = append(pages, map[string]any{"source_file_asset_id": fileAssetID})
	}
	return workerruntime.CreateTaskInput{
		TaskType: "ocr", QueueName: "ocr", SourceType: "ocr_task", SourceID: task.ID,
		IdempotencyKey: "ocr-task:" + task.ID, PayloadSchemaVersion: "ocr-task.v1",
		Payload: map[string]any{
			"ocr_task_id": task.ID, "submission_id": task.SubmissionID,
			"engine": task.Engine, "engine_version": task.EngineVersion,
			"pages": pages,
		},
		MaxAttempts: 3, RetryBackoffSeconds: 30,
	}
}

func runtimeCompleteInput(task Task, leaseToken string) workerruntime.CompleteInput {
	return workerruntime.CompleteInput{
		LeaseToken: leaseToken, ResultSchemaVersion: RuntimeResultSchema,
		DurationMS: task.DurationMS, Result: RuntimeResult(task),
	}
}

// Runtime 只保存 OCR 原响应的指纹。识别文本仍由 OCR 来源表保管，回放时拒绝缺失或已变更的结果。
func runtimeReceiptInput(task Task, runtimeTask workerruntime.Task, result CompleteTaskInput) (workerruntime.CompleteInput, error) {
	input := runtimeCompleteInput(task, result.RuntimeLeaseToken)
	if runtimeTask.Status == workerruntime.StatusSucceeded {
		switch runtimeTask.ResultSchemaVersion {
		case RuntimeResultSchema:
			if task.CompletedAt == nil || !matchesPersistedCompletion(task, result) {
				return workerruntime.CompleteInput{}, ErrResultConflict
			}
			// 旧任务未保存响应指纹。结果行由原事务统一生成，时间不一致时已无法证明还原了原响应。
			for _, row := range task.Results {
				if !task.CompletedAt.Equal(row.CreatedAt) {
					return workerruntime.CompleteInput{}, ErrResultConflict
				}
			}
			return input, nil
		case runtimeResultReceiptSchema:
		default:
			return workerruntime.CompleteInput{}, ErrResultConflict
		}
	}
	response, err := json.Marshal(task)
	if err != nil {
		return workerruntime.CompleteInput{}, err
	}
	digest := sha256.Sum256(response)
	input.ResultSchemaVersion = runtimeResultReceiptSchema
	input.Result["response_sha256"] = hex.EncodeToString(digest[:])
	return input, nil
}

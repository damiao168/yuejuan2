package imagequality

import (
	"context"
	"database/sql"
	"encoding/json"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const qualityReceiptVersion = "image-quality-result.v2"

func qualityResultFields(run Run) map[string]any {
	return map[string]any{
		"quality_run_id": run.ID, "normalized_file_asset_id": run.NormalizedFileAssetID,
		"quality_status": run.QualityStatus, "result_version": run.ResultVersion,
	}
}

func saveQualityResult(ctx context.Context, tx *sql.Tx, task workerruntime.Task, run Run, input ResultInput) error {
	response, err := json.Marshal(run)
	if err != nil {
		return err
	}
	result := qualityResultFields(run)
	result["source_result_hash"] = resultPayloadHash(input)
	result["response_json"] = string(response)
	_, err = workerruntime.CompleteTaskInTx(ctx, tx, task.TenantID, task.ID, workerruntime.CompleteInput{
		LeaseToken: input.LeaseToken, ResultSchemaVersion: qualityReceiptVersion, Result: result, DurationMS: input.DurationMS,
	})
	return err
}

func replayQualityResult(ctx context.Context, tx *sql.Tx, task workerruntime.Task, run Run, input ResultInput) (Run, error) {
	fingerprint := resultPayloadHash(input)
	response := run
	var result map[string]any
	switch task.ResultSchemaVersion {
	case qualityReceiptVersion:
		// 重放读取首次响应。图片清理或后续重新质检不改变已接受结果的指纹。
		response = Run{}
		snapshot, ok := task.Result["response_json"].(string)
		if !ok || json.Unmarshal([]byte(snapshot), &response) != nil ||
			response.TenantID != task.TenantID || response.ID != task.SourceID ||
			response.AttemptNo != task.AttemptCount || response.ProcessingStatus != ProcessingCompleted {
			return Run{}, workerruntime.ErrConflict
		}
		result = qualityResultFields(response)
		result["source_result_hash"] = fingerprint
		result["response_json"] = snapshot
	case "image-quality-result.v1":
		// 旧回执没有响应快照。只有完成的原始运行仍保留匹配的完整输入哈希时才能重放。
		if run.ProcessingStatus != ProcessingCompleted || run.AttemptNo != input.AttemptNo ||
			run.LeaseToken != input.LeaseToken || run.ResultPayloadHash != fingerprint {
			return Run{}, workerruntime.ErrConflict
		}
		result = qualityResultFields(run)
	default:
		return Run{}, workerruntime.ErrConflict
	}
	if _, err := workerruntime.CompleteTaskInTx(ctx, tx, task.TenantID, task.ID, workerruntime.CompleteInput{
		LeaseToken: input.LeaseToken, ResultSchemaVersion: task.ResultSchemaVersion, Result: result, DurationMS: input.DurationMS,
	}); err != nil {
		return Run{}, err
	}
	return response, nil
}

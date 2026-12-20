package capture

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/google/uuid"
)

type unmarkedPageRow struct {
	SubmissionPageID string         `json:"submission_page_id"`
	CapturePageID    string         `json:"capture_page_id"`
	FileAssetID      string         `json:"file_asset_id"`
	SourceIndex      int            `json:"source_index"`
	Status           string         `json:"status"`
	Identity         map[string]any `json:"page_identity"`
}

// 先按源页绑定各级 ID，避免依赖不同表的 RETURNING 行顺序。
func buildUnmarkedPages(scope decodedFileScope, pages []DecodedPageInput) ([]unmarkedPageRow, []map[string]any) {
	rows := make([]unmarkedPageRow, len(pages))
	var tasks []map[string]any
	if scope.file.UploadGroupID == "" {
		tasks = make([]map[string]any, 0, len(pages))
	}
	for i, page := range pages {
		status, fields := decodedPageMetadata(scope.file, page, decodedCapturePageResult{
			barcodeStatus: "none", barcode: barcodeEvaluation{Evidence: []any{}},
		})
		row := unmarkedPageRow{
			SubmissionPageID: uuid.NewString(), CapturePageID: uuid.NewString(),
			FileAssetID: page.FileAssetID, SourceIndex: page.SourceIndex,
			Status: status, Identity: fields,
		}
		rows[i] = row
		if scope.file.UploadGroupID == "" {
			tasks = append(tasks, decodedQualityPayload(scope.submissionID, page, row.SubmissionPageID, row.CapturePageID))
		}
	}
	return rows, tasks
}

// 只用于已锁定批次和文件、刚创建答卷且没有条码的解码结果。
// 分表写入，外键和行触发器可以读到前一步的记录。
func insertUnmarkedPagesTx(ctx context.Context, tx *sql.Tx, scope decodedFileScope, pages []DecodedPageInput) error {
	rows, tasks := buildUnmarkedPages(scope, pages)
	batch, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	if err = execDecodedBatchTx(ctx, tx, len(rows), `
INSERT INTO submission_page(id,tenant_id,submission_id,file_asset_id,page_no,status,quality_status,quality_override,quality_issues)
SELECT p.submission_page_id,$1,$2::uuid,p.file_asset_id,p.source_index,'uploaded','unchecked','{}','[]'
FROM jsonb_to_recordset($3::jsonb) p(submission_page_id uuid,file_asset_id uuid,source_index int)
ORDER BY p.source_index`, scope.tenantID, scope.submissionID, batch); err != nil {
		return err
	}
	if err = execDecodedBatchTx(ctx, tx, len(rows), `
INSERT INTO capture_page(id,tenant_id,capture_batch_id,capture_file_id,source_index,submission_id,submission_page_id,
 assigned_page_no,sequence_no,decoded_file_asset_id,status,page_identity,match_candidates)
SELECT p.capture_page_id,$1,$2::uuid,$3::uuid,p.source_index,$4::uuid,p.submission_page_id,
 p.source_index,$5::int+p.source_index,p.file_asset_id,p.status,p.page_identity,'[]'
FROM jsonb_to_recordset($6::jsonb) p(capture_page_id uuid,submission_page_id uuid,file_asset_id uuid,source_index int,status text,page_identity jsonb)
ORDER BY p.source_index`, scope.tenantID, scope.file.CaptureBatchID, scope.file.ID, scope.submissionID, scope.sequenceBase, batch); err != nil {
		return err
	}
	// 上传组的最终答卷和页码要等组齐后才能确定，质检运行必须引用归组后的答卷。
	if len(tasks) == 0 {
		return nil
	}
	return queueDecodedQualityTasksTx(ctx, tx, scope, tasks)
}

func decodedQualityPayload(submissionID string, p DecodedPageInput, submissionPageID, capturePageID string) map[string]any {
	return map[string]any{
		"run_id": uuid.NewString(), "submission_id": submissionID, "submission_page_id": submissionPageID,
		"capture_page_id": capturePageID, "page_no": p.SourceIndex, "source_file_asset_id": p.FileAssetID,
		"source_sha256": p.SHA256, "download_url": "/api/v1/files/" + p.FileAssetID + "/download",
		"profile_name": "opencv-default", "profile_version": "v2", "profile_config_hash": "sha256:opencv-default-v2-local-focus-hard-gates",
		"metric_schema_version": "image-quality-metrics-v2", "report_schema_version": "image-quality-report-v2",
	}
}

// 组齐后同批任务可分属不同答卷。答卷 ID 来自服务端生成的逐页任务，沿用文件事务的租户和上传人。
// 按任务原序写入，组内页号从 1 反复开始，不能用它为整批排序。
func queueDecodedQualityTasksTx(ctx context.Context, tx *sql.Tx, scope decodedFileScope, tasks []map[string]any) error {
	batch, err := json.Marshal(tasks)
	if err != nil {
		return err
	}
	if err = execDecodedBatchTx(ctx, tx, len(tasks), `
INSERT INTO submission_page_quality_run(id,tenant_id,submission_id,submission_page_id,source_file_asset_id,source_sha256,processing_status,
 profile_name,profile_version,profile_config_hash,metric_schema_version,report_schema_version)
SELECT q.run_id,$1,q.submission_id,q.submission_page_id,q.source_file_asset_id,q.source_sha256,'pending',
 q.profile_name,q.profile_version,q.profile_config_hash,q.metric_schema_version,q.report_schema_version
FROM jsonb_array_elements($2::jsonb) WITH ORDINALITY AS t(payload,position)
CROSS JOIN LATERAL jsonb_to_record(t.payload) q(run_id uuid,submission_id uuid,submission_page_id uuid,source_file_asset_id uuid,source_sha256 text,
 profile_name text,profile_version text,profile_config_hash text,metric_schema_version text,report_schema_version text)
ORDER BY t.position`, scope.tenantID, batch); err != nil {
		return err
	}
	return execDecodedBatchTx(ctx, tx, len(tasks), `
WITH tasks AS (
 SELECT payload,position,'capture-quality:'||(payload->>'capture_page_id')||':'||(payload->>'source_sha256') AS task_key
 FROM jsonb_array_elements($2::jsonb) WITH ORDINALITY AS t(payload,position)
)
INSERT INTO agent_worker_task(tenant_id,task_type,queue_name,source_type,source_id,priority,payload,payload_schema_version,
 idempotency_key,dedupe_key,max_attempts,retry_backoff_seconds,created_by)
SELECT $1,'image_quality','image-quality','image_quality_run',(payload->>'run_id')::uuid,70,payload,'image-quality.v1',
 task_key,task_key,3,30,$3::uuid FROM tasks ORDER BY position`, scope.tenantID, batch, scope.file.UploadedBy)
}

func execDecodedBatchTx(ctx context.Context, tx *sql.Tx, expected int, query string, args ...any) error {
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	// 行触发器跳过某页也会使整套结果不完整，不能让调用方继续标记文件完成。
	if count != int64(expected) {
		return ErrConflict
	}
	return nil
}

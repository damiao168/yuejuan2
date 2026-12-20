package capture

import (
	"context"
	"database/sql"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

// decodeResultUploadMode 拒绝混用普通资产和意图。旧客户端提交的有效资产引用保持原回执形状。
func decodeResultUploadMode(input FileResultInput) (bool, error) {
	if len(input.Pages) == 0 {
		return false, nil
	}
	direct := input.Pages[0].UploadIntentID != ""
	for _, page := range input.Pages {
		if page.UploadIntentID == "" && !direct {
			continue
		}
		if !direct || page.FileAssetID != "" || !db.IsCanonicalUUID(page.UploadIntentID) || !validDecodeUploadDigest(page.SHA256) {
			return false, ErrInvalidInput
		}
	}
	if direct && (input.DetectedContentType != "application/pdf" || input.OriginalPageCount != len(input.Pages) || len(input.Pages) > decodeUploadMaxPages) {
		return false, ErrInvalidInput
	}
	return direct, nil
}

func ensureLegacyDecodeAttempt(ctx context.Context, tx *sql.Tx, file File, task workerruntime.Task) error {
	if file.ContentType != "application/pdf" || task.TaskType != "capture_file_decode" {
		return nil
	}
	var direct bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM capture_decode_upload_intent
WHERE tenant_id=$1::uuid AND task_id=$2::uuid AND attempt_no=$3)`, file.TenantID, task.ID, task.AttemptCount).Scan(&direct)
	if err == nil && direct {
		return ErrConflict
	}
	return err
}

// materializeDecodeUploads 在已锁定批次、文件和任务的结果事务中提交每一个意图。
// 返回的资产 ID 仅供领域写入。完成指纹继续使用 Worker 提交的原始意图引用。
func materializeDecodeUploads(ctx context.Context, tx *sql.Tx, file File, task workerruntime.Task, input FileResultInput) ([]DecodedPageInput, error) {
	target, err := decodeUploadSource(ctx, tx, file, task)
	if err != nil {
		return nil, err
	}
	if len(input.Pages) > target.maxPages {
		return nil, ErrInvalidInput
	}
	lease := DecodeUploadLease{TenantID: file.TenantID, FileID: file.ID, TaskID: task.ID, Token: input.LeaseToken,
		InstanceID: task.WorkerInstanceID, AttemptNo: task.AttemptCount}
	if err := validateDecodeResultIntents(ctx, tx, lease, target, input.Pages); err != nil {
		return nil, err
	}
	if err := insertDecodeUploadAssets(ctx, tx, lease); err != nil {
		return nil, files.MapUploadReceiptObjectWriteError(err)
	}
	// 复用的活跃资产也要持共享锁，避免结果写入前被并行删除或改为不可读。
	assetIDs, err := lockDecodeUploadAssets(ctx, tx, lease, len(input.Pages))
	if err != nil {
		return nil, err
	}
	if err := files.GuardUploadReceiptObjects(ctx, tx, decodeUploadObjects, lease.TenantID, lease.TaskID, lease.AttemptNo); err != nil {
		return nil, err
	}
	if _, err := decodeUploadNow(ctx, tx, target.deadline); err != nil {
		return nil, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE capture_decode_upload_intent i SET
  status='committed',file_asset_id=a.id,committed_at=clock_timestamp()
FROM file_asset a WHERE i.tenant_id=$1::uuid AND i.task_id=$2::uuid AND i.attempt_no=$3 AND i.status='verified'
  AND `+decodeUploadAssetMatch, lease.TenantID, lease.TaskID, lease.AttemptNo)
	if err != nil {
		return nil, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if changed != int64(len(input.Pages)) {
		return nil, ErrConflict
	}
	pages := append([]DecodedPageInput(nil), input.Pages...)
	for i := range pages {
		pages[i].FileAssetID = assetIDs[i]
	}
	return pages, nil
}

func validateDecodeResultIntents(ctx context.Context, tx *sql.Tx, lease DecodeUploadLease, target decodeUploadTarget, pages []DecodedPageInput) error {
	rows, err := tx.QueryContext(ctx, `SELECT `+decodeUploadColumns+` FROM capture_decode_upload_intent
WHERE tenant_id=$1::uuid AND task_id=$2::uuid AND attempt_no=$3 AND status<>'expired' ORDER BY page_no FOR UPDATE`,
		lease.TenantID, lease.TaskID, lease.AttemptNo)
	if err != nil {
		return err
	}
	defer rows.Close()
	index := 0
	for rows.Next() {
		if index >= len(pages) {
			return ErrConflict
		}
		record, err := scanDecodeUpload(rows, lease.TenantID)
		if err != nil {
			return err
		}
		page := pages[index]
		if !record.Verified || !record.matches(lease, target) || page.SourceIndex != index+1 || record.page != page.SourceIndex ||
			page.UploadIntentID != record.Asset.ID || page.SHA256 != record.Asset.HashSHA256 || page.Width != record.width || page.Height != record.height {
			return ErrConflict
		}
		index++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if index != len(pages) {
		return ErrConflict
	}
	return rows.Close()
}

func insertDecodeUploadAssets(ctx context.Context, tx *sql.Tx, lease DecodeUploadLease) error {
	// 同一采集文件可能含两张相同页面。按散列挑首个对象，并沿用旧资产的归属和摘要唯一键。
	_, err := tx.ExecContext(ctx, `INSERT INTO file_asset
(id,tenant_id,school_id,exam_id,owner_type,owner_id,original_name,content_type,size_bytes,hash_sha256,
 storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status,verified_at)
SELECT DISTINCT ON (sha256) id,tenant_id,school_id,exam_id,'capture_page_decoded',capture_file_id,
  'page-' || lpad(page_no::text,4,'0') || '.png',content_type,size_bytes,sha256,storage_bucket,storage_key,
  'private',uploaded_by,'active',verified_at
FROM capture_decode_upload_intent
WHERE tenant_id=$1::uuid AND task_id=$2::uuid AND attempt_no=$3 AND status='verified'
ORDER BY sha256,page_no ON CONFLICT DO NOTHING`, lease.TenantID, lease.TaskID, lease.AttemptNo)
	return err
}

// 旧代理可能未显式写学校列，匹配的原考试提供学校归属。限定有效私有对象和原采集文件。
const decodeUploadAssetMatch = `a.tenant_id=i.tenant_id AND a.hash_sha256=i.sha256 AND a.owner_type='capture_page_decoded'
  AND a.owner_id=i.capture_file_id AND a.exam_id=i.exam_id AND (a.school_id IS NULL OR a.school_id=i.school_id)
  AND a.submission_id IS NULL AND a.visibility='private' AND a.content_type=i.content_type AND a.size_bytes=i.size_bytes
  AND a.lifecycle_status='active' AND a.deleted_at IS NULL AND a.storage_key<>''`

// 相同页面可能共享资产，以实际关联的物理对象加锁。
const decodeUploadObjects = `SELECT DISTINCT a.storage_bucket,a.storage_key
FROM capture_decode_upload_intent i JOIN file_asset a ON ` + decodeUploadAssetMatch + `
WHERE i.tenant_id=$1::uuid AND i.task_id=$2::uuid AND i.attempt_no=$3 AND i.status='verified'`

func lockDecodeUploadAssets(ctx context.Context, tx *sql.Tx, lease DecodeUploadLease, pageCount int) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT i.page_no,a.id::text FROM capture_decode_upload_intent i JOIN file_asset a
ON `+decodeUploadAssetMatch+` WHERE i.tenant_id=$1::uuid AND i.task_id=$2::uuid AND i.attempt_no=$3 AND i.status='verified'
ORDER BY i.page_no FOR SHARE OF a`, lease.TenantID, lease.TaskID, lease.AttemptNo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	assets := make([]string, 0, pageCount)
	for rows.Next() {
		var page int
		var assetID string
		if err := rows.Scan(&page, &assetID); err != nil {
			return nil, err
		}
		if page != len(assets)+1 {
			return nil, ErrConflict
		}
		assets = append(assets, assetID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(assets) != pageCount {
		return nil, ErrConflict
	}
	return assets, rows.Close()
}

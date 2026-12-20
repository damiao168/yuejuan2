package capture

import (
	"context"
	"database/sql"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func ensureLegacyRegistrationAttempt(ctx context.Context, tx *sql.Tx, tenantID string, task workerruntime.Task) error {
	if task.TaskType != "page_registration" {
		return nil
	}
	var direct bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM registration_upload_intent
WHERE tenant_id=$1::uuid AND task_id=$2::uuid AND attempt_no=$3)`, tenantID, task.ID, task.AttemptCount).Scan(&direct)
	if err == nil && direct {
		return ErrConflict
	}
	return err
}

// materializeRegistrationUploads 共用结果事务的运行和任务锁。只有全部槽位与冻结布局匹配才激活切图。
func materializeRegistrationUploads(ctx context.Context, tx *sql.Tx, tenantID string, run RegistrationRun, task workerruntime.Task, input RegistrationResultInput) (RegistrationResultInput, error) {
	target, err := registrationUploadSource(ctx, tx, tenantID, run, task)
	if err != nil {
		return RegistrationResultInput{}, err
	}
	lease := RegistrationUploadLease{TenantID: tenantID, RunID: run.ID, TaskID: task.ID, Token: input.LeaseToken,
		InstanceID: task.WorkerInstanceID, AttemptNo: task.AttemptCount}
	count := 1 + len(target.layout.questionBoxes) + len(target.layout.groups)
	if err := lockRegistrationUploadIntents(ctx, tx, lease, target, count); err != nil {
		return RegistrationResultInput{}, err
	}
	if err := insertRegistrationUploadAssets(ctx, tx, lease); err != nil {
		return RegistrationResultInput{}, files.MapUploadReceiptObjectWriteError(err)
	}
	uploads, err := lockRegistrationUploadAssets(ctx, tx, lease, count)
	if err != nil {
		return RegistrationResultInput{}, err
	}
	resolved, err := resolveRegistrationUploadResult(ctx, tenantID, target.examID, run.ID, task.Payload, target.layout, input, uploads)
	if err != nil {
		return RegistrationResultInput{}, err
	}
	if err := files.GuardUploadReceiptObjects(ctx, tx, registrationUploadObjects, lease.TenantID, lease.TaskID, lease.AttemptNo); err != nil {
		return RegistrationResultInput{}, err
	}
	if _, err = decodeUploadNow(ctx, tx, target.deadline); err != nil {
		return RegistrationResultInput{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE registration_upload_intent i SET
  status='committed',file_asset_id=a.id,committed_at=clock_timestamp()
FROM file_asset a WHERE i.tenant_id=$1::uuid AND i.task_id=$2::uuid AND i.attempt_no=$3 AND i.status='verified'
  AND `+registrationUploadAssetMatch, tenantID, task.ID, task.AttemptCount)
	if err != nil {
		return RegistrationResultInput{}, err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return RegistrationResultInput{}, err
	}
	if updated != int64(count) {
		return RegistrationResultInput{}, ErrConflict
	}
	return resolved, nil
}

const registrationUploadObjects = `SELECT DISTINCT a.storage_bucket,a.storage_key
FROM registration_upload_intent i JOIN file_asset a ON ` + registrationUploadAssetMatch + `
WHERE i.tenant_id=$1::uuid AND i.task_id=$2::uuid AND i.attempt_no=$3 AND i.status='verified'`

func lockRegistrationUploadIntents(ctx context.Context, tx *sql.Tx, lease RegistrationUploadLease, target registrationUploadTarget, count int) error {
	rows, err := tx.QueryContext(ctx, `SELECT `+registrationUploadColumns+` FROM registration_upload_intent
WHERE tenant_id=$1::uuid AND task_id=$2::uuid AND attempt_no=$3 AND status<>'expired' ORDER BY slot_kind,slot_key FOR UPDATE`,
		lease.TenantID, lease.TaskID, lease.AttemptNo)
	if err != nil {
		return err
	}
	defer rows.Close()
	got := 0
	for rows.Next() {
		record, err := scanRegistrationUpload(rows, lease.TenantID)
		if err != nil {
			return err
		}
		if !record.Verified || !record.matches(lease, target) || !target.layout.permits(record.slot) {
			return ErrConflict
		}
		got++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if got != count {
		return ErrConflict
	}
	return rows.Close()
}

func insertRegistrationUploadAssets(ctx context.Context, tx *sql.Tx, lease RegistrationUploadLease) error {
	// 整页和切图片段归属类型不同。同一运行下的两个切图可以保留各自槽位，同时复用同摘要资产。
	_, err := tx.ExecContext(ctx, `INSERT INTO file_asset
(id,tenant_id,school_id,exam_id,submission_id,owner_type,owner_id,original_name,content_type,size_bytes,hash_sha256,
 storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status,verified_at)
SELECT DISTINCT ON (owner_type,sha256) id,tenant_id,school_id,exam_id,submission_id,owner_type,registration_run_id,
  CASE WHEN slot_kind='registered_page' THEN 'registered.png' WHEN slot_kind='grading_group_crop' THEN 'grading-group.png' ELSE 'segment.png' END,
  content_type,size_bytes,sha256,storage_bucket,storage_key,'private',uploaded_by,'active',verified_at
FROM (
 SELECT i.*,CASE WHEN slot_kind='registered_page' THEN 'page_registration_output' ELSE 'answer_segment_crop' END AS owner_type
 FROM registration_upload_intent i WHERE tenant_id=$1::uuid AND task_id=$2::uuid AND attempt_no=$3 AND status='verified'
) pending ORDER BY owner_type,sha256,slot_kind,slot_key ON CONFLICT DO NOTHING`, lease.TenantID, lease.TaskID, lease.AttemptNo)
	return err
}

const registrationUploadAssetMatch = `a.tenant_id=i.tenant_id AND a.hash_sha256=i.sha256 AND a.owner_id=i.registration_run_id
  AND a.owner_type=CASE WHEN i.slot_kind='registered_page' THEN 'page_registration_output' ELSE 'answer_segment_crop' END
  AND a.exam_id=i.exam_id AND (a.school_id IS NULL OR a.school_id=i.school_id) AND (a.submission_id IS NULL OR a.submission_id=i.submission_id)
  AND a.visibility='private' AND a.content_type=i.content_type AND a.size_bytes=i.size_bytes AND a.lifecycle_status='active'
  AND a.deleted_at IS NULL AND a.storage_key<>''`

func lockRegistrationUploadAssets(ctx context.Context, tx *sql.Tx, lease RegistrationUploadLease, count int) (map[registrationUploadSlot]resolvedRegistrationUpload, error) {
	rows, err := tx.QueryContext(ctx, `SELECT i.slot_kind,i.slot_key,i.id::text,a.id::text,a.exam_id::text,
a.owner_type,a.owner_id::text,a.content_type,a.size_bytes,a.hash_sha256
FROM registration_upload_intent i JOIN file_asset a ON `+registrationUploadAssetMatch+`
WHERE i.tenant_id=$1::uuid AND i.task_id=$2::uuid AND i.attempt_no=$3 AND i.status='verified'
ORDER BY i.slot_kind,i.slot_key FOR SHARE OF a`, lease.TenantID, lease.TaskID, lease.AttemptNo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	assets := make(map[registrationUploadSlot]resolvedRegistrationUpload, count)
	for rows.Next() {
		var slot registrationUploadSlot
		var upload resolvedRegistrationUpload
		out := &upload.asset
		if err := rows.Scan(&slot.kind, &slot.key, &upload.intentID, &out.ID, &out.ExamID, &out.OwnerType, &out.OwnerID, &out.ContentType, &out.SizeBytes, &out.HashSHA256); err != nil {
			return nil, err
		}
		if _, exists := assets[slot]; exists {
			return nil, ErrConflict
		}
		assets[slot] = upload
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(assets) != count {
		return nil, ErrConflict
	}
	return assets, rows.Close()
}

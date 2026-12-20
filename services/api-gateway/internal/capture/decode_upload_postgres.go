package capture

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"math"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

const (
	decodeUploadMaxPages = 500
	decodeUploadTTL      = 2 * time.Minute
	decodeUploadGrace    = 30 * time.Second
	decodeUploadColumns  = `id::text, capture_file_id::text, task_id::text, attempt_no, page_no, generation,
worker_instance_id, lease_sha256, school_id::text, exam_id::text, uploaded_by::text, storage_bucket,
storage_key, content_type, size_bytes, sha256, width, height, status, expires_at`
)

type decodeUploadTarget struct {
	examID, schoolID, uploaderID string
	maxPages                     int
	deadline                     time.Time
}

type decodeUploadRecord struct {
	DecodeUploadIntent
	fileID, taskID, instanceID, leaseDigest, status string
	attempt, page, generation, width, height        int
}

func validDecodeUploadLease(lease DecodeUploadLease) bool {
	return db.IsCanonicalUUID(lease.TenantID) && db.IsCanonicalUUID(lease.FileID) && db.IsCanonicalUUID(lease.TaskID) &&
		lease.AttemptNo > 0 && lease.Token != "" && lease.InstanceID != ""
}

func validDecodeUploadInput(input DecodeUploadInput) bool {
	return input.SourceIndex > 0 && input.SourceIndex <= decodeUploadMaxPages && input.Width > 0 && input.Width <= math.MaxInt32 &&
		input.Height > 0 && input.Height <= math.MaxInt32 && input.SizeBytes > 0 && input.SizeBytes <= 5<<30 &&
		validDecodeUploadDigest(input.SHA256) && input.Bucket != "" && strings.TrimSpace(input.Bucket) == input.Bucket && len(input.Bucket) <= 63
}

func validDecodeUploadDigest(digest string) bool {
	decoded, err := hex.DecodeString(digest)
	return err == nil && len(decoded) == sha256.Size && digest == strings.ToLower(digest)
}

func decodeUploadLeaseDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func scanDecodeUpload(row scanner, tenantID string) (decodeUploadRecord, error) {
	var record decodeUploadRecord
	asset := &record.Asset
	err := row.Scan(&asset.ID, &record.fileID, &record.taskID, &record.attempt, &record.page, &record.generation,
		&record.instanceID, &record.leaseDigest, &asset.SchoolID, &asset.ExamID, &asset.UploadedBy, &asset.StorageBucket,
		&asset.StorageKey, &asset.ContentType, &asset.SizeBytes, &asset.HashSHA256, &record.width, &record.height, &record.status, &record.ExpiresAt)
	if err != nil {
		return decodeUploadRecord{}, mapNotFound(err)
	}
	asset.TenantID, asset.OwnerType, asset.OwnerID = tenantID, "capture_page_decoded", record.fileID
	record.Verified = record.status == "verified"
	return record, nil
}

func (record decodeUploadRecord) matches(lease DecodeUploadLease, target decodeUploadTarget) bool {
	return record.fileID == lease.FileID && record.taskID == lease.TaskID && record.attempt == lease.AttemptNo &&
		record.instanceID == lease.InstanceID && record.leaseDigest == decodeUploadLeaseDigest(lease.Token) &&
		record.Asset.ExamID == target.examID && record.Asset.SchoolID == target.schoolID && record.Asset.UploadedBy == target.uploaderID
}

func decodeUploadSource(ctx context.Context, tx *sql.Tx, file File, task workerruntime.Task) (decodeUploadTarget, error) {
	if task.TaskType != "capture_file_decode" || task.SourceType != "capture_file" || task.SourceID != file.ID ||
		task.QueueName != "page-processing" || task.WorkerService != "page-processing" || task.LeaseExpiresAt == nil ||
		(task.Status != workerruntime.StatusLeased && task.Status != workerruntime.StatusRunning) {
		return decodeUploadTarget{}, workerruntime.ErrLeaseMismatch
	}
	maxPages, valid := task.Payload["max_pages"].(float64)
	if !valid || maxPages < 1 || maxPages > decodeUploadMaxPages || maxPages != math.Trunc(maxPages) ||
		task.Payload["capture_file_id"] != file.ID || task.Payload["file_asset_id"] != file.FileAssetID ||
		task.Payload["content_type"] != "application/pdf" || file.ContentType != "application/pdf" || task.Payload["sha256"] != file.SHA256 ||
		(file.Status != "queued" && file.Status != "processing" && file.Status != "failed") {
		return decodeUploadTarget{}, ErrConflict
	}
	target := decodeUploadTarget{uploaderID: file.UploadedBy, maxPages: int(maxPages), deadline: *task.LeaseExpiresAt}
	// 文件和任务已锁定。考试及学校取自实际批次，并与原件资产和冻结任务分别核对。
	err := tx.QueryRowContext(ctx, `SELECT b.exam_id::text,e.school_id::text
FROM capture_batch b JOIN exam e ON e.tenant_id=b.tenant_id AND e.id=b.exam_id
JOIN file_asset a ON a.tenant_id=b.tenant_id AND a.id=$3::uuid AND a.exam_id=e.id
WHERE b.tenant_id=$1::uuid AND b.id=$2::uuid AND b.status<>'cancelled' AND b.deleted_at IS NULL
  AND e.deleted_at IS NULL AND e.school_id IS NOT NULL AND a.deleted_at IS NULL AND a.lifecycle_status='active'
  AND (a.school_id IS NULL OR a.school_id=e.school_id) AND a.content_type='application/pdf'
  AND a.hash_sha256=$4`, file.TenantID, file.CaptureBatchID, file.FileAssetID, file.SHA256).Scan(&target.examID, &target.schoolID)
	if err != nil {
		return decodeUploadTarget{}, mapNotFound(err)
	}
	if task.Payload["exam_id"] != target.examID {
		return decodeUploadTarget{}, ErrConflict
	}
	return target, nil
}

func lockDecodeUploadTarget(ctx context.Context, tx *sql.Tx, lease DecodeUploadLease) (decodeUploadTarget, error) {
	// 上传、回调和批次取消共用批次→文件→任务→意图的取锁顺序。
	if err := lockFileBatchTx(ctx, tx, lease.TenantID, lease.FileID); err != nil {
		return decodeUploadTarget{}, err
	}
	file, err := scanFile(tx.QueryRowContext(ctx, `SELECT `+fileColumns+` FROM capture_file
WHERE tenant_id=$1::uuid AND id=$2::uuid AND deleted_at IS NULL FOR UPDATE`, lease.TenantID, lease.FileID))
	if err != nil {
		return decodeUploadTarget{}, err
	}
	task, err := workerruntime.LockTaskForCompletionInTx(ctx, tx, lease.TenantID, lease.TaskID, lease.Token)
	if err != nil {
		return decodeUploadTarget{}, err
	}
	if task.WorkerInstanceID != lease.InstanceID || task.AttemptCount != lease.AttemptNo {
		return decodeUploadTarget{}, workerruntime.ErrLeaseMismatch
	}
	return decodeUploadSource(ctx, tx, file, task)
}

func decodeUploadNow(ctx context.Context, tx *sql.Tx, deadline time.Time) (time.Time, error) {
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return time.Time{}, err
	}
	if !now.Before(deadline) {
		return time.Time{}, workerruntime.ErrLeaseExpired
	}
	return now, nil
}

// PrepareDecodeUpload 复用适用的同页意图。过期签名重开时换键，已核验的页不随签名一同过期。
func (s *PostgresStore) PrepareDecodeUpload(ctx context.Context, lease DecodeUploadLease, input DecodeUploadInput) (DecodeUploadIntent, error) {
	if !validDecodeUploadLease(lease) || !validDecodeUploadInput(input) {
		return DecodeUploadIntent{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	defer tx.Rollback()
	target, err := lockDecodeUploadTarget(ctx, tx, lease)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	if input.SourceIndex > target.maxPages {
		return DecodeUploadIntent{}, ErrInvalidInput
	}
	previous, err := scanDecodeUpload(tx.QueryRowContext(ctx, `SELECT `+decodeUploadColumns+` FROM capture_decode_upload_intent
WHERE tenant_id=$1::uuid AND task_id=$2::uuid AND attempt_no=$3 AND page_no=$4
ORDER BY generation DESC LIMIT 1 FOR UPDATE`, lease.TenantID, lease.TaskID, lease.AttemptNo, input.SourceIndex), lease.TenantID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return DecodeUploadIntent{}, err
	}
	now, err := decodeUploadNow(ctx, tx, target.deadline)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	if previous.Asset.ID != "" {
		if !previous.matches(lease, target) || previous.Asset.StorageBucket != input.Bucket || previous.Asset.HashSHA256 != input.SHA256 ||
			previous.Asset.SizeBytes != input.SizeBytes || previous.width != input.Width || previous.height != input.Height || previous.status == "committed" {
			return DecodeUploadIntent{}, ErrConflict
		}
		if previous.Verified || (previous.status == "pending" && now.Before(previous.ExpiresAt)) {
			return previous.DecodeUploadIntent, tx.Commit()
		}
		if previous.status == "pending" {
			if _, err := tx.ExecContext(ctx, `UPDATE capture_decode_upload_intent SET status='expired',expired_at=clock_timestamp()
WHERE tenant_id=$1::uuid AND id=$2::uuid`, lease.TenantID, previous.Asset.ID); err != nil {
				return DecodeUploadIntent{}, err
			}
		}
	}
	deadline := now.Add(decodeUploadTTL)
	if target.deadline.Before(deadline) {
		deadline = target.deadline
	}
	if deadline.Sub(now) < time.Second {
		return DecodeUploadIntent{}, workerruntime.ErrLeaseExpired
	}
	id := uuid.NewString()
	key := "tenant/" + lease.TenantID + "/capture-worker-upload/" + id + ".png"
	record, err := scanDecodeUpload(tx.QueryRowContext(ctx, `INSERT INTO capture_decode_upload_intent
(id,tenant_id,capture_file_id,task_id,attempt_no,page_no,generation,worker_instance_id,lease_sha256,school_id,exam_id,uploaded_by,
 storage_bucket,storage_key,size_bytes,sha256,width,height,expires_at)
VALUES ($1::uuid,$2::uuid,$3::uuid,$4::uuid,$5,$6,$7,$8,$9,$10::uuid,$11::uuid,$12::uuid,$13,$14,$15,$16,$17,$18,$19)
RETURNING `+decodeUploadColumns, id, lease.TenantID, lease.FileID, lease.TaskID, lease.AttemptNo, input.SourceIndex,
		previous.generation+1, lease.InstanceID, decodeUploadLeaseDigest(lease.Token), target.schoolID, target.examID, target.uploaderID,
		input.Bucket, key, input.SizeBytes, input.SHA256, input.Width, input.Height, deadline), lease.TenantID)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	return record.DecodeUploadIntent, tx.Commit()
}

// ReadDecodeUpload 检查是否可以核验该对象，或返回当前尝试已经接受的意图。
func (s *PostgresStore) ReadDecodeUpload(ctx context.Context, lease DecodeUploadLease, id string) (DecodeUploadIntent, error) {
	return s.decodeUploadForVerification(ctx, lease, id, false)
}

// VerifyDecodeUpload 在调用方完成对象 HEAD 后重新检查租约及对象代。回执仍不对普通文件路由可见。
func (s *PostgresStore) VerifyDecodeUpload(ctx context.Context, lease DecodeUploadLease, id string) (DecodeUploadIntent, error) {
	return s.decodeUploadForVerification(ctx, lease, id, true)
}

func (s *PostgresStore) decodeUploadForVerification(ctx context.Context, lease DecodeUploadLease, id string, verified bool) (DecodeUploadIntent, error) {
	if !validDecodeUploadLease(lease) || !db.IsCanonicalUUID(id) {
		return DecodeUploadIntent{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	defer tx.Rollback()
	target, err := lockDecodeUploadTarget(ctx, tx, lease)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	record, err := scanDecodeUpload(tx.QueryRowContext(ctx, `SELECT `+decodeUploadColumns+` FROM capture_decode_upload_intent
WHERE tenant_id=$1::uuid AND id=$2::uuid AND capture_file_id=$3::uuid AND task_id=$4::uuid AND attempt_no=$5 FOR UPDATE`,
		lease.TenantID, id, lease.FileID, lease.TaskID, lease.AttemptNo), lease.TenantID)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	now, err := decodeUploadNow(ctx, tx, target.deadline)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	if !record.matches(lease, target) || record.page > target.maxPages || (record.status != "verified" && record.status != "pending") {
		return DecodeUploadIntent{}, ErrConflict
	}
	// 只给仍在原来的活动尝试且尚未被新代取代的在途 PUT 留短暂确认窗口。
	if !record.Verified && !now.Before(record.ExpiresAt.Add(decodeUploadGrace)) {
		return DecodeUploadIntent{}, ErrConflict
	}
	if !record.Verified && verified {
		if _, err := tx.ExecContext(ctx, `UPDATE capture_decode_upload_intent SET status='verified',verified_at=clock_timestamp()
WHERE tenant_id=$1::uuid AND id=$2::uuid`, lease.TenantID, id); err != nil {
			return DecodeUploadIntent{}, err
		}
		record.Verified = true
	}
	return record.DecodeUploadIntent, tx.Commit()
}

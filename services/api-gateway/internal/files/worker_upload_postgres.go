package files

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

const workerUploadTTL = 120 * time.Second

const normalizedWorkerOwner = "submission_page_normalized"

const workerUploadColumns = `
id::text, storage_bucket, storage_key, content_type, size_bytes, sha256, expires_at, status,
COALESCE(file_asset_id::text,''), COALESCE(school_id::text,''), exam_id::text, submission_id::text, submission_page_id::text,
uploaded_by::text, worker_instance_id, lease_sha256`

type workerUploadRecord struct {
	WorkerUploadIntent
	status, assetID                           string
	schoolID, examID, submissionID, pageID    string
	uploadedBy, workerInstanceID, leaseSHA256 string
}

type workerUploadTarget struct {
	schoolID, examID, submissionID, pageID string
	collectorID, taskCreatorID             string
	leaseUntil                             time.Time
}

var _ WorkerUploadStore = (*PostgresStore)(nil)

func (s *PostgresStore) PrepareWorkerUpload(ctx context.Context, lease WorkerUploadLease, input WorkerUploadInput) (WorkerUploadIntent, error) {
	if !validWorkerUploadLease(lease) || strings.TrimSpace(input.Bucket) == "" || input.ContentType != "image/png" ||
		input.SizeBytes <= 0 || input.SizeBytes > maxSinglePutBytes {
		return WorkerUploadIntent{}, ErrInvalidFile
	}
	digest := fileSHA256(input.SHA256)
	if digest == nil || hex.EncodeToString(digest) != input.SHA256 {
		return WorkerUploadIntent{}, ErrInvalidFile
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WorkerUploadIntent{}, err
	}
	defer tx.Rollback()
	target, err := lockWorkerUploadTarget(ctx, tx, lease)
	if err != nil {
		return WorkerUploadIntent{}, err
	}
	asset, err := findWorkerUploadAsset(ctx, tx, lease.TenantID, target, input.SHA256, input.ContentType, input.SizeBytes)
	if err != nil {
		return WorkerUploadIntent{}, err
	}
	if asset.ID != "" {
		if _, err := workerUploadClock(ctx, tx, target.leaseUntil); err != nil {
			return WorkerUploadIntent{}, err
		}
		return WorkerUploadIntent{ID: asset.ID, Asset: &asset}, tx.Commit()
	}

	pending, err := scanWorkerUpload(tx.QueryRowContext(ctx, `
SELECT `+workerUploadColumns+` FROM worker_file_upload_intent
WHERE tenant_id=$1::uuid AND task_id=$2::uuid AND attempt_no=$3 AND run_id=$4::uuid AND status<>'expired' FOR UPDATE`,
		lease.TenantID, lease.TaskID, lease.AttemptNo, lease.RunID))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return WorkerUploadIntent{}, err
	}
	now, err := workerUploadClock(ctx, tx, target.leaseUntil)
	if err != nil {
		return WorkerUploadIntent{}, err
	}
	if pending.ID != "" {
		if pending.status == "committed" {
			return WorkerUploadIntent{}, ErrConflict
		}
		if pending.ExpiresAt.After(now) {
			if !workerUploadMatches(pending, target, lease) || pending.Bucket != input.Bucket || pending.ContentType != input.ContentType ||
				pending.SHA256 != input.SHA256 || pending.SizeBytes != input.SizeBytes {
				return WorkerUploadIntent{}, ErrConflict
			}
			// 重试复用原对象键和签名截止时间。续租不能延长已签名对象的回收窗口。
			return pending.WorkerUploadIntent, tx.Commit()
		}
		if _, err := tx.ExecContext(ctx, `UPDATE worker_file_upload_intent SET status='expired'
WHERE tenant_id=$1::uuid AND id=$2::uuid AND status='pending'`, lease.TenantID, pending.ID); err != nil {
			return WorkerUploadIntent{}, err
		}
	}
	uploader, err := workerUploadUploader(ctx, tx, lease, target)
	if err != nil {
		return WorkerUploadIntent{}, err
	}
	id := uuid.NewString()
	key := "tenant/" + lease.TenantID + "/worker-upload/" + id + ".png"
	deadline := minTime(now.Add(workerUploadTTL), target.leaseUntil)
	record, err := scanWorkerUpload(tx.QueryRowContext(ctx, `
INSERT INTO worker_file_upload_intent (tenant_id,id,run_id,task_id,attempt_no,worker_instance_id,lease_sha256,
  school_id,exam_id,submission_id,submission_page_id,uploaded_by,storage_bucket,storage_key,content_type,size_bytes,sha256,expires_at)
VALUES ($1::uuid,$2::uuid,$3::uuid,$4::uuid,$5,$6,$7,NULLIF($8,'')::uuid,$9::uuid,$10::uuid,$11::uuid,$12::uuid,$13,$14,$15,$16,$17,$18)
RETURNING `+workerUploadColumns, lease.TenantID, id, lease.RunID, lease.TaskID, lease.AttemptNo, lease.WorkerInstanceID,
		workerUploadTokenHash(lease.Token), target.schoolID, target.examID, target.submissionID, target.pageID,
		uploader, input.Bucket, key, input.ContentType, input.SizeBytes, input.SHA256, deadline))
	if err != nil {
		return WorkerUploadIntent{}, err
	}
	return record.WorkerUploadIntent, tx.Commit()
}

// GetWorkerUpload 返回本次租约可提交的对象坐标，或同一尝试已确认的资产回执。
func (s *PostgresStore) GetWorkerUpload(ctx context.Context, lease WorkerUploadLease, id string) (WorkerUploadIntent, error) {
	if !validWorkerUploadLease(lease) || !db.IsCanonicalUUID(id) {
		return WorkerUploadIntent{}, ErrInvalidFile
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WorkerUploadIntent{}, err
	}
	defer tx.Rollback()
	target, err := lockWorkerUploadTarget(ctx, tx, lease)
	if err != nil {
		return WorkerUploadIntent{}, err
	}
	record, err := lockWorkerUploadIntent(ctx, tx, target, lease, id)
	if err != nil {
		return WorkerUploadIntent{}, err
	}
	return record.WorkerUploadIntent, tx.Commit()
}

// CommitWorkerUpload 只供调用方在完整 HEAD 摘要验证成功后调用。租约、截止时间和去重结果在事务内重查。
func (s *PostgresStore) CommitWorkerUpload(ctx context.Context, lease WorkerUploadLease, id string) (FileAsset, error) {
	if !validWorkerUploadLease(lease) || !db.IsCanonicalUUID(id) {
		return FileAsset{}, ErrInvalidFile
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FileAsset{}, err
	}
	defer tx.Rollback()
	target, err := lockWorkerUploadTarget(ctx, tx, lease)
	if err != nil {
		return FileAsset{}, err
	}
	record, err := lockWorkerUploadIntent(ctx, tx, target, lease, id)
	if err != nil {
		return FileAsset{}, err
	}
	if record.Asset != nil {
		return *record.Asset, tx.Commit()
	}

	// 待件独立登记，不占用普通文件的归属和摘要唯一键。有并行提交时只复用同归属的 active 资产。
	var asset FileAsset
	err = scanAsset(tx.QueryRowContext(ctx, `
INSERT INTO file_asset (id,tenant_id,school_id,exam_id,submission_id,owner_type,owner_id,original_name,
  content_type,size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status,verified_at)
VALUES ($1::uuid,$2::uuid,NULLIF($3,'')::uuid,$4::uuid,$5::uuid,$6,$7::uuid,'normalized.png',
  $8,$9,$10,$11,$12,'private',$13::uuid,'active',clock_timestamp())
ON CONFLICT DO NOTHING
RETURNING `+assetColumns, record.ID, lease.TenantID, record.schoolID, record.examID, record.submissionID, normalizedWorkerOwner,
		record.pageID, record.ContentType, record.SizeBytes, record.SHA256, record.Bucket, record.Key, record.uploadedBy), &asset)
	if errors.Is(err, ErrNotFound) {
		asset, err = findWorkerUploadAsset(ctx, tx, lease.TenantID, target, record.SHA256, record.ContentType, record.SizeBytes)
		if err == nil && asset.ID == "" {
			err = ErrConflict
		}
	}
	if err != nil {
		return FileAsset{}, MapUploadReceiptObjectWriteError(err)
	}
	// 命中摘要去重时，实际提交的对象键来自复用资产，不能锁待上传的候选对象。
	if err := GuardUploadReceiptObjects(ctx, tx, `SELECT storage_bucket,storage_key FROM file_asset
WHERE tenant_id=$1::uuid AND id=$2::uuid AND lifecycle_status='active' AND deleted_at IS NULL`, lease.TenantID, asset.ID); err != nil {
		return FileAsset{}, err
	}
	// 插入可能等待另一写入释放唯一键。即使此前通过校验，过期后也要回滚本次新资产。
	if _, err := workerUploadClock(ctx, tx, minTime(target.leaseUntil, record.ExpiresAt)); err != nil {
		return FileAsset{}, err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE worker_file_upload_intent SET status='committed',file_asset_id=$3::uuid,committed_at=clock_timestamp()
WHERE tenant_id=$1::uuid AND id=$2::uuid AND status='pending'`, lease.TenantID, record.ID, asset.ID); err != nil {
		return FileAsset{}, err
	}
	return asset, tx.Commit()
}

func validWorkerUploadLease(lease WorkerUploadLease) bool {
	return db.IsCanonicalUUID(lease.TenantID) && db.IsCanonicalUUID(lease.RunID) && db.IsCanonicalUUID(lease.TaskID) &&
		(lease.ActorID == "" || db.IsCanonicalUUID(lease.ActorID)) &&
		lease.AttemptNo > 0 && lease.Token != "" && lease.WorkerInstanceID != ""
}

func lockWorkerUploadTarget(ctx context.Context, tx *sql.Tx, lease WorkerUploadLease) (workerUploadTarget, error) {
	var target workerUploadTarget
	var status, token, instance, sourceID string
	var attemptNo int
	var runUntil sql.NullTime
	// 与质量结果提交保持 run、task、答卷、页面顺序。对象存储请求不持有这些锁。
	err := tx.QueryRowContext(ctx, `
SELECT q.submission_id::text,q.submission_page_id::text,q.source_file_asset_id::text,q.processing_status,
       COALESCE(q.lease_token,''),COALESCE(q.worker_instance_id,''),q.attempt_no,q.lease_expires_at
FROM submission_page_quality_run q JOIN tenant t ON t.id=q.tenant_id
WHERE q.tenant_id=$1::uuid AND q.id=$2::uuid AND q.deleted_at IS NULL AND t.deleted_at IS NULL AND t.status='active'
FOR UPDATE OF q`, lease.TenantID, lease.RunID).Scan(&target.submissionID, &target.pageID, &sourceID,
		&status, &token, &instance, &attemptNo, &runUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return target, ErrNotFound
	}
	if err != nil {
		return target, err
	}
	if status != "processing" || token != lease.Token || instance != lease.WorkerInstanceID || attemptNo != lease.AttemptNo || !runUntil.Valid {
		return target, ErrConflict
	}
	task, err := workerruntime.LockTaskForCompletionInTx(ctx, tx, lease.TenantID, lease.TaskID, lease.Token)
	if errors.Is(err, workerruntime.ErrLeaseExpired) || errors.Is(err, workerruntime.ErrLeaseMismatch) ||
		errors.Is(err, workerruntime.ErrNotFound) || errors.Is(err, workerruntime.ErrInvalidTransition) ||
		errors.Is(err, workerruntime.ErrSourceActivation) {
		return target, ErrConflict
	}
	if err != nil {
		return target, err
	}
	if (task.Status != workerruntime.StatusLeased && task.Status != workerruntime.StatusRunning) ||
		task.TaskType != "image_quality" || task.QueueName != "image-quality" || task.SourceType != "image_quality_run" ||
		task.SourceID != lease.RunID || task.AttemptCount != lease.AttemptNo || task.WorkerInstanceID != lease.WorkerInstanceID ||
		task.WorkerService != "image-quality-worker" || task.LeaseExpiresAt == nil {
		return target, ErrConflict
	}
	target.leaseUntil = minTime(runUntil.Time, *task.LeaseExpiresAt)
	target.taskCreatorID = task.CreatedBy
	err = tx.QueryRowContext(ctx, `
SELECT s.exam_id::text,COALESCE(e.school_id::text,''),s.collected_by::text
FROM submission s JOIN exam e ON e.tenant_id=s.tenant_id AND e.id=s.exam_id AND e.deleted_at IS NULL
WHERE s.tenant_id=$1::uuid AND s.id=$2::uuid AND s.deleted_at IS NULL FOR SHARE OF s`, lease.TenantID, target.submissionID).
		Scan(&target.examID, &target.schoolID, &target.collectorID)
	if errors.Is(err, sql.ErrNoRows) {
		return target, ErrNotFound
	}
	if err != nil {
		return target, err
	}
	var matched int
	err = tx.QueryRowContext(ctx, `
SELECT 1 FROM submission_page WHERE tenant_id=$1::uuid AND submission_id=$2::uuid AND id=$3::uuid
  AND file_asset_id=$4::uuid AND deleted_at IS NULL FOR SHARE`, lease.TenantID, target.submissionID, target.pageID, sourceID).Scan(&matched)
	if errors.Is(err, sql.ErrNoRows) {
		return target, ErrConflict
	}
	return target, err
}

func lockWorkerUploadIntent(ctx context.Context, tx *sql.Tx, target workerUploadTarget, lease WorkerUploadLease, id string) (workerUploadRecord, error) {
	record, err := scanWorkerUpload(tx.QueryRowContext(ctx, `
SELECT `+workerUploadColumns+` FROM worker_file_upload_intent
WHERE tenant_id=$1::uuid AND id=$2::uuid AND run_id=$3::uuid AND task_id=$4::uuid AND attempt_no=$5 FOR UPDATE`,
		lease.TenantID, id, lease.RunID, lease.TaskID, lease.AttemptNo))
	if err != nil {
		return record, err
	}
	if !workerUploadMatches(record, target, lease) || record.status == "expired" {
		return record, ErrConflict
	}
	expires := target.leaseUntil
	if record.status == "committed" {
		asset, err := findWorkerUploadAsset(ctx, tx, lease.TenantID, target, record.SHA256, record.ContentType, record.SizeBytes)
		if err != nil {
			return record, err
		}
		if asset.ID == "" || asset.ID != record.assetID {
			return record, ErrConflict
		}
		record.Asset = &asset
	} else {
		expires = minTime(expires, record.ExpiresAt)
	}
	_, err = workerUploadClock(ctx, tx, expires)
	return record, err
}

func findWorkerUploadAsset(ctx context.Context, tx *sql.Tx, tenantID string, target workerUploadTarget, hash, contentType string, size int64) (FileAsset, error) {
	var asset FileAsset
	var visible bool
	err := tx.QueryRowContext(ctx, `
SELECT (exam_id=$5::uuid AND submission_id=$6::uuid AND (school_id IS NULL OR school_id=NULLIF($7,'')::uuid)
  AND lifecycle_status='active' AND visibility='private' AND deleted_at IS NULL AND content_type=$8 AND size_bytes=$9) IS TRUE
FROM file_asset WHERE tenant_id=$1::uuid AND owner_type=$2 AND owner_id=$3::uuid AND hash_sha256=$4 FOR SHARE`,
		tenantID, normalizedWorkerOwner, target.pageID, hash, target.examID, target.submissionID, target.schoolID, contentType, size).Scan(&visible)
	if errors.Is(err, sql.ErrNoRows) {
		return asset, nil
	}
	if err != nil {
		return asset, err
	}
	if !visible {
		return asset, ErrConflict
	}
	err = scanAsset(tx.QueryRowContext(ctx, `SELECT `+assetColumns+`
FROM file_asset WHERE tenant_id=$1::uuid AND owner_type=$2 AND owner_id=$3::uuid AND hash_sha256=$4`,
		tenantID, normalizedWorkerOwner, target.pageID, hash), &asset)
	return asset, err
}

func workerUploadUploader(ctx context.Context, tx *sql.Tx, lease WorkerUploadLease, target workerUploadTarget) (string, error) {
	actor := lease.ActorID
	if actor == "" {
		actor = target.taskCreatorID
		if actor == "" {
			actor = target.collectorID
		}
	}
	// 跨租户任务上下文不携带原租户用户。此时代表任务创建者或采集者记账，实际 Worker 由意图记录。
	var id string
	err := tx.QueryRowContext(ctx, `SELECT id::text FROM app_user WHERE tenant_id=$1::uuid AND id=$2::uuid`, lease.TenantID, actor).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrForbidden
	}
	return id, err
}

func workerUploadMatches(record workerUploadRecord, target workerUploadTarget, lease WorkerUploadLease) bool {
	return record.schoolID == target.schoolID && record.examID == target.examID && record.submissionID == target.submissionID &&
		record.pageID == target.pageID && record.workerInstanceID == lease.WorkerInstanceID && record.leaseSHA256 == workerUploadTokenHash(lease.Token)
}

func workerUploadTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func scanWorkerUpload(row *sql.Row) (workerUploadRecord, error) {
	var record workerUploadRecord
	err := row.Scan(&record.ID, &record.Bucket, &record.Key, &record.ContentType, &record.SizeBytes, &record.SHA256,
		&record.ExpiresAt, &record.status, &record.assetID, &record.schoolID, &record.examID, &record.submissionID, &record.pageID,
		&record.uploadedBy, &record.workerInstanceID, &record.leaseSHA256)
	if errors.Is(err, sql.ErrNoRows) {
		return record, ErrNotFound
	}
	return record, err
}

func workerUploadClock(ctx context.Context, tx *sql.Tx, expires time.Time) (time.Time, error) {
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return time.Time{}, err
	}
	if !expires.After(now) {
		return time.Time{}, ErrConflict
	}
	return now, nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

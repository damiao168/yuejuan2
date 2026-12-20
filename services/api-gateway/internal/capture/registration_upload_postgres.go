package capture

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

// RegistrationUploadLease 来自已认证的页面配准任务，写入时再次锁定运行和实际租约。
type RegistrationUploadLease struct {
	TenantID, RunID, TaskID, Token, InstanceID string
	AttemptNo                                  int
}

type RegistrationUploadInput struct {
	Bucket, SHA256, SlotKind, SlotKey string
	SizeBytes                         int64
}

// RegistrationUploadStore 在对象存储请求前后校验同一次配准尝试。Verify 方法只由已校验摘要的调用方使用。
type RegistrationUploadStore interface {
	PrepareRegistrationUpload(context.Context, RegistrationUploadLease, RegistrationUploadInput) (DecodeUploadIntent, error)
	ReadRegistrationUpload(context.Context, RegistrationUploadLease, string) (DecodeUploadIntent, error)
	VerifyRegistrationUpload(context.Context, RegistrationUploadLease, string) (DecodeUploadIntent, error)
}

const registrationUploadColumns = `id::text,registration_run_id::text,task_id::text,attempt_no,slot_kind,slot_key,generation,
worker_instance_id,lease_sha256,school_id::text,exam_id::text,submission_id::text,uploaded_by::text,
storage_bucket,storage_key,content_type,size_bytes,sha256,status,expires_at`

type registrationUploadTarget struct {
	examID, schoolID, submissionID, uploaderID string
	deadline                                   time.Time
	layout                                     registrationUploadLayout
}

type registrationUploadRecord struct {
	DecodeUploadIntent
	slot                                    registrationUploadSlot
	runID, taskID, instance, digest, status string
	attempt, generation                     int
}

func validRegistrationUploadLease(lease RegistrationUploadLease) bool {
	return db.IsCanonicalUUID(lease.TenantID) && db.IsCanonicalUUID(lease.RunID) && db.IsCanonicalUUID(lease.TaskID) &&
		lease.AttemptNo > 0 && lease.Token != "" && lease.InstanceID != ""
}

func scanRegistrationUpload(row scanner, tenantID string) (registrationUploadRecord, error) {
	var record registrationUploadRecord
	asset := &record.Asset
	err := row.Scan(&asset.ID, &record.runID, &record.taskID, &record.attempt, &record.slot.kind, &record.slot.key, &record.generation,
		&record.instance, &record.digest, &asset.SchoolID, &asset.ExamID, &asset.SubmissionID, &asset.UploadedBy,
		&asset.StorageBucket, &asset.StorageKey, &asset.ContentType, &asset.SizeBytes, &asset.HashSHA256, &record.status, &record.ExpiresAt)
	if err != nil {
		return registrationUploadRecord{}, mapNotFound(err)
	}
	asset.TenantID, asset.OwnerID, asset.OwnerType = tenantID, record.runID, "answer_segment_crop"
	if record.slot == registeredPageSlot {
		asset.OwnerType = "page_registration_output"
	}
	record.Verified = record.status == "verified"
	return record, nil
}

func (record registrationUploadRecord) matches(lease RegistrationUploadLease, target registrationUploadTarget) bool {
	return record.runID == lease.RunID && record.taskID == lease.TaskID && record.attempt == lease.AttemptNo &&
		record.instance == lease.InstanceID && record.digest == decodeUploadLeaseDigest(lease.Token) &&
		record.Asset.SchoolID == target.schoolID && record.Asset.ExamID == target.examID &&
		record.Asset.SubmissionID == target.submissionID && record.Asset.UploadedBy == target.uploaderID
}

func registrationUploadSource(ctx context.Context, tx *sql.Tx, tenantID string, run RegistrationRun, task workerruntime.Task) (registrationUploadTarget, error) {
	if task.TaskType != "page_registration" || task.SourceType != "page_registration_run" || task.SourceID != run.ID ||
		task.ID != run.RuntimeTaskID || task.QueueName != "page-processing" || task.WorkerService != "page-processing" || task.LeaseExpiresAt == nil ||
		(task.Status != workerruntime.StatusLeased && task.Status != workerruntime.StatusRunning) {
		return registrationUploadTarget{}, workerruntime.ErrLeaseMismatch
	}
	if (run.ProcessingStatus != "processing" && run.ProcessingStatus != "retryable_error") ||
		task.Payload["registration_run_id"] != run.ID || task.Payload["capture_page_id"] != run.CapturePageID ||
		task.Payload["source_file_asset_id"] != run.SourceFileAssetID || task.Payload["template_id"] != run.TemplateID ||
		task.Payload["template_content_hash"] != run.TemplateContentHash || task.Payload["page_no"] != float64(run.PageNo) ||
		!db.IsCanonicalUUID(task.CreatedBy) {
		return registrationUploadTarget{}, ErrConflict
	}
	layout, err := readRegistrationUploadLayout(task.Payload)
	if err != nil {
		return registrationUploadTarget{}, err
	}
	target := registrationUploadTarget{deadline: *task.LeaseExpiresAt, uploaderID: task.CreatedBy, layout: layout}
	// 规范化图必须仍是答卷页的当前图。先尝试锁定当前页，避免与先改页再失效运行的事务互等。
	err = tx.QueryRowContext(ctx, `SELECT e.id::text,e.school_id::text,s.id::text
FROM page_registration_run pr
JOIN capture_page cp ON cp.tenant_id=pr.tenant_id AND cp.id=pr.capture_page_id AND cp.submission_page_id=pr.submission_page_id
JOIN capture_batch cb ON cb.tenant_id=cp.tenant_id AND cb.id=cp.capture_batch_id
JOIN submission_page sp ON sp.tenant_id=cp.tenant_id AND sp.id=cp.submission_page_id AND sp.submission_id=cp.submission_id
JOIN submission s ON s.tenant_id=sp.tenant_id AND s.id=sp.submission_id AND s.exam_id=cb.exam_id
JOIN exam e ON e.tenant_id=s.tenant_id AND e.id=s.exam_id
JOIN file_asset a ON a.tenant_id=sp.tenant_id AND a.id=sp.normalized_file_asset_id AND a.id=pr.source_file_asset_id
WHERE pr.tenant_id=$1::uuid AND pr.id=$2::uuid AND cp.status='registration' AND cp.deleted_at IS NULL
  AND cb.status<>'cancelled' AND cb.deleted_at IS NULL AND sp.deleted_at IS NULL AND sp.quality_status='passed'
  AND s.deleted_at IS NULL AND e.deleted_at IS NULL AND e.school_id IS NOT NULL AND a.deleted_at IS NULL AND a.lifecycle_status='active'
  AND a.exam_id=e.id AND (a.school_id IS NULL OR a.school_id=e.school_id) AND (a.submission_id IS NULL OR a.submission_id=s.id)
  AND a.owner_type='submission_page_normalized' AND a.owner_id=sp.id AND a.hash_sha256=pr.source_sha256 AND a.content_type='image/png'
  AND pr.id=(SELECT latest.id FROM page_registration_run latest
             WHERE latest.tenant_id=pr.tenant_id AND latest.capture_page_id=pr.capture_page_id
               AND latest.deleted_at IS NULL AND latest.processing_status<>'invalidated'
             ORDER BY latest.created_at DESC,latest.id DESC LIMIT 1)
FOR NO KEY UPDATE OF cp NOWAIT FOR SHARE OF sp,a NOWAIT`, tenantID, run.ID).Scan(&target.examID, &target.schoolID, &target.submissionID)
	if err != nil {
		return registrationUploadTarget{}, mapNotFound(mapCaptureRowLockError(err))
	}
	if task.Payload["exam_id"] != target.examID {
		return registrationUploadTarget{}, ErrConflict
	}
	return target, nil
}

func lockRegistrationUploadTarget(ctx context.Context, tx *sql.Tx, lease RegistrationUploadLease) (registrationUploadTarget, error) {
	run, err := scanRegistrationRun(tx.QueryRowContext(ctx, `SELECT `+registrationColumns+` FROM page_registration_run
WHERE tenant_id=$1::uuid AND id=$2::uuid AND deleted_at IS NULL FOR UPDATE`, lease.TenantID, lease.RunID))
	if err != nil {
		return registrationUploadTarget{}, err
	}
	task, err := workerruntime.LockTaskForCompletionInTx(ctx, tx, lease.TenantID, lease.TaskID, lease.Token)
	if err != nil {
		return registrationUploadTarget{}, err
	}
	if task.WorkerInstanceID != lease.InstanceID || task.AttemptCount != lease.AttemptNo {
		return registrationUploadTarget{}, workerruntime.ErrLeaseMismatch
	}
	return registrationUploadSource(ctx, tx, lease.TenantID, run, task)
}

// PrepareRegistrationUpload 为冻结布局中的产物分配一个短期签名代。重签不会更改旧对象的身份。
func (s *PostgresStore) PrepareRegistrationUpload(ctx context.Context, lease RegistrationUploadLease, input RegistrationUploadInput) (DecodeUploadIntent, error) {
	if !validRegistrationUploadLease(lease) || !validDecodeUploadDigest(input.SHA256) || input.SizeBytes <= 0 || input.SizeBytes > 5<<30 ||
		input.Bucket == "" || len(input.Bucket) > 63 || strings.TrimSpace(input.Bucket) != input.Bucket {
		return DecodeUploadIntent{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	defer tx.Rollback()
	target, err := lockRegistrationUploadTarget(ctx, tx, lease)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	if !target.layout.permits(registrationUploadSlot{kind: input.SlotKind, key: input.SlotKey}) {
		return DecodeUploadIntent{}, ErrInvalidInput
	}
	previous, err := scanRegistrationUpload(tx.QueryRowContext(ctx, `SELECT `+registrationUploadColumns+` FROM registration_upload_intent
WHERE tenant_id=$1::uuid AND task_id=$2::uuid AND attempt_no=$3 AND slot_kind=$4 AND slot_key=$5
ORDER BY generation DESC LIMIT 1 FOR UPDATE`, lease.TenantID, lease.TaskID, lease.AttemptNo, input.SlotKind, input.SlotKey), lease.TenantID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return DecodeUploadIntent{}, err
	}
	now, err := decodeUploadNow(ctx, tx, target.deadline)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	if previous.Asset.ID != "" {
		if !previous.matches(lease, target) || previous.Asset.StorageBucket != input.Bucket || previous.Asset.HashSHA256 != input.SHA256 ||
			previous.Asset.SizeBytes != input.SizeBytes || previous.status == "committed" {
			return DecodeUploadIntent{}, ErrConflict
		}
		if previous.Verified || (previous.status == "pending" && now.Before(previous.ExpiresAt)) {
			return previous.DecodeUploadIntent, tx.Commit()
		}
		if previous.status == "pending" {
			if _, err := tx.ExecContext(ctx, `UPDATE registration_upload_intent SET status='expired',expired_at=clock_timestamp()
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
	key := "tenant/" + lease.TenantID + "/registration-worker-upload/" + id + ".png"
	created, err := scanRegistrationUpload(tx.QueryRowContext(ctx, `INSERT INTO registration_upload_intent
(id,tenant_id,registration_run_id,task_id,attempt_no,slot_kind,slot_key,generation,worker_instance_id,lease_sha256,school_id,exam_id,
 submission_id,uploaded_by,storage_bucket,storage_key,size_bytes,sha256,expires_at)
VALUES ($1::uuid,$2::uuid,$3::uuid,$4::uuid,$5,$6,$7,$8,$9,$10,$11::uuid,$12::uuid,$13::uuid,$14::uuid,$15,$16,$17,$18,$19)
RETURNING `+registrationUploadColumns, id, lease.TenantID, lease.RunID, lease.TaskID, lease.AttemptNo, input.SlotKind, input.SlotKey,
		previous.generation+1, lease.InstanceID, decodeUploadLeaseDigest(lease.Token), target.schoolID, target.examID, target.submissionID,
		target.uploaderID, input.Bucket, key, input.SizeBytes, input.SHA256, deadline), lease.TenantID)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	return created.DecodeUploadIntent, tx.Commit()
}

func (s *PostgresStore) ReadRegistrationUpload(ctx context.Context, lease RegistrationUploadLease, id string) (DecodeUploadIntent, error) {
	return s.registrationUploadForVerification(ctx, lease, id, false)
}

func (s *PostgresStore) VerifyRegistrationUpload(ctx context.Context, lease RegistrationUploadLease, id string) (DecodeUploadIntent, error) {
	return s.registrationUploadForVerification(ctx, lease, id, true)
}

func (s *PostgresStore) registrationUploadForVerification(ctx context.Context, lease RegistrationUploadLease, id string, verified bool) (DecodeUploadIntent, error) {
	if !validRegistrationUploadLease(lease) || !db.IsCanonicalUUID(id) {
		return DecodeUploadIntent{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	defer tx.Rollback()
	target, err := lockRegistrationUploadTarget(ctx, tx, lease)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	record, err := scanRegistrationUpload(tx.QueryRowContext(ctx, `SELECT `+registrationUploadColumns+` FROM registration_upload_intent
WHERE tenant_id=$1::uuid AND id=$2::uuid AND registration_run_id=$3::uuid AND task_id=$4::uuid AND attempt_no=$5 FOR UPDATE`,
		lease.TenantID, id, lease.RunID, lease.TaskID, lease.AttemptNo), lease.TenantID)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	now, err := decodeUploadNow(ctx, tx, target.deadline)
	if err != nil {
		return DecodeUploadIntent{}, err
	}
	if !record.matches(lease, target) || !target.layout.permits(record.slot) || (record.status != "verified" && record.status != "pending") ||
		(!record.Verified && !now.Before(record.ExpiresAt.Add(decodeUploadGrace))) {
		return DecodeUploadIntent{}, ErrConflict
	}
	if !record.Verified && verified {
		if _, err := tx.ExecContext(ctx, `UPDATE registration_upload_intent SET status='verified',verified_at=clock_timestamp()
WHERE tenant_id=$1::uuid AND id=$2::uuid`, lease.TenantID, id); err != nil {
			return DecodeUploadIntent{}, err
		}
		record.Verified = true
	}
	return record.DecodeUploadIntent, tx.Commit()
}

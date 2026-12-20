package files

import (
	"context"
	"database/sql"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/jackc/pgx/v5/pgconn"
)

func workerProxyStoragePrefix(tenantID string) string {
	return "tenant/" + tenantID + "/files/worker-proxy/"
}

// ResolveWorkerProxyUpload 只允许活动租约给该任务的持久化来源上传 PNG。
// 请求中的学校、考试和答卷只用于核对。上传者取自业务记录，平台 Worker 不借用本租户内的账号权限。
func (s *PostgresStore) ResolveWorkerProxyUpload(ctx context.Context, task workerruntime.Task, input CreateAssetInput) (CreateAssetInput, error) {
	return resolveWorkerProxyUpload(ctx, s.db, proxyUploadLeaseSQL, task, input)
}

// ActivateWorkerProxyUpload 在对象校验完成后重新核验任务，并锁住租约直到资产状态提交。
func (s *PostgresStore) ActivateWorkerProxyUpload(ctx context.Context, task workerruntime.Task, input CreateAssetInput, asset FileAsset) (FileAsset, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FileAsset{}, err
	}
	defer tx.Rollback()
	current, err := resolveWorkerProxyUpload(ctx, tx, proxyUploadLockedLeaseSQL, task, input)
	if err != nil {
		return FileAsset{}, err
	}
	if current.UploadedBy != input.UploadedBy || !matchesWorkerUploadAsset(asset, current) {
		return FileAsset{}, ErrForbidden
	}
	from := []string{LifecyclePendingUpload, LifecycleUploadFailed}
	if asset.Lifecycle == LifecycleMissingObject {
		from = []string{LifecycleMissingObject}
	}
	asset, err = transitionAsset(ctx, tx, current.TenantID, asset.ID, asset.Revision, assetTransition{from: from, to: LifecycleActive})
	if err != nil {
		return FileAsset{}, err
	}
	return asset, tx.Commit()
}

func resolveWorkerProxyUpload(ctx context.Context, queryer assetQueryer, leaseQuery string, task workerruntime.Task, input CreateAssetInput) (CreateAssetInput, error) {
	if !db.IsCanonicalUUID(task.TenantID) || !db.IsCanonicalUUID(task.ID) || !db.IsCanonicalUUID(task.SourceID) ||
		!db.IsCanonicalUUID(input.OwnerID) || input.TenantID != task.TenantID || input.ContentType != "image/png" ||
		task.LeaseToken == "" || task.WorkerService == "" || task.WorkerInstanceID == "" || task.AttemptCount < 1 {
		return CreateAssetInput{}, ErrForbidden
	}
	rule := proxyUploadRule(input.OwnerType)
	if rule.query == "" || task.TaskType != rule.taskType || task.SourceType != rule.sourceType || task.QueueName != rule.queue {
		return CreateAssetInput{}, ErrForbidden
	}
	// 租约与业务来源在同一次查询中核对。读取模式不把数据库锁带入对象存储操作。
	// 租约载荷中的 ID 必须与业务记录的小写带连字符 UUID 字符串完全一致。
	// 查询直接比较 JSON 值，缺失或无效的字段会被拒绝，无需把载荷解析成 UUID。
	var ownerID, schoolID, examID, submissionID, uploaderID string
	err := queryer.QueryRowContext(ctx, leaseQuery+rule.query,
		task.TenantID, task.ID, task.LeaseToken, task.WorkerService, task.WorkerInstanceID,
		task.AttemptCount, task.SourceID, rule.taskType, rule.sourceType, rule.queue).
		Scan(&ownerID, &schoolID, &examID, &submissionID, &uploaderID)
	if errors.Is(err, sql.ErrNoRows) {
		return CreateAssetInput{}, ErrForbidden
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
		return CreateAssetInput{}, ErrConflict
	}
	if err != nil {
		return CreateAssetInput{}, err
	}
	if ownerID != input.OwnerID || (input.SchoolID != "" && input.SchoolID != schoolID) ||
		(input.ExamID != "" && input.ExamID != examID) || (input.SubmissionID != "" && input.SubmissionID != submissionID) ||
		!db.IsCanonicalUUID(uploaderID) {
		return CreateAssetInput{}, ErrForbidden
	}
	input.SchoolID, input.ExamID, input.SubmissionID, input.UploadedBy = schoolID, examID, submissionID, uploaderID
	return input, nil
}

type workerProxyUploadRule struct {
	taskType, sourceType, queue, query string
}

func proxyUploadRule(ownerType string) workerProxyUploadRule {
	switch ownerType {
	case "capture_page_decoded":
		return workerProxyUploadRule{"capture_file_decode", "capture_file", "page-processing", proxyDecodedPageSQL}
	case "page_registration_output", "answer_segment_crop":
		return workerProxyUploadRule{"page_registration", "page_registration_run", "page-processing", proxyRegistrationSQL}
	case "page_registration_correction_preview":
		return workerProxyUploadRule{"page_registration_correction_preview", "page_registration_correction", "page-processing", proxyCorrectionSQL}
	case normalizedWorkerOwner:
		return workerProxyUploadRule{"image_quality", "image_quality_run", "image-quality", proxyNormalizedPageSQL}
	case "import":
		return workerProxyUploadRule{"layout", "paper_import_job", "page-processing", proxyPaperImportSQL}
	case "omr_evidence":
		return workerProxyUploadRule{"omr_extract", "omr_run", "page-processing", proxyOMREvidenceSQL}
	default:
		return workerProxyUploadRule{}
	}
}

const proxyUploadLeasePredicate = `
WITH lease AS (
  SELECT t.* FROM agent_worker_task t
  JOIN tenant n ON n.id=t.tenant_id AND n.status='active' AND n.deleted_at IS NULL
  WHERE t.tenant_id=$1::uuid AND t.id=$2::uuid AND t.lease_token=$3 AND t.worker_service=$4
    AND t.worker_instance_id=$5 AND t.attempt_count=$6 AND t.source_id=$7::uuid
    AND t.task_type=$8 AND t.source_type=$9 AND t.queue_name=$10
    AND t.status IN ('leased','running') AND t.lease_expires_at > clock_timestamp()`

const proxyUploadLeaseSQL = proxyUploadLeasePredicate + ")\n"
const proxyUploadLockedLeaseSQL = proxyUploadLeasePredicate + " FOR UPDATE OF t NOWAIT)\n"

// 解码产物的 owner 是采集文件，不是答卷。归组和答卷关联在解码结果提交后建立。
const proxyDecodedPageSQL = `
SELECT f.id::text,COALESCE(e.school_id::text,''),e.id::text,'',f.uploaded_by::text
FROM lease l
JOIN capture_file f ON f.tenant_id=l.tenant_id AND f.id=l.source_id AND f.deleted_at IS NULL
JOIN capture_batch b ON b.tenant_id=f.tenant_id AND b.id=f.capture_batch_id AND b.deleted_at IS NULL AND b.status<>'cancelled'
JOIN exam e ON e.tenant_id=b.tenant_id AND e.id=b.exam_id AND e.deleted_at IS NULL
JOIN file_asset a ON a.tenant_id=f.tenant_id AND a.id=f.file_asset_id AND a.exam_id=e.id
  AND a.lifecycle_status='active' AND a.deleted_at IS NULL AND a.hash_sha256=f.sha256 AND a.content_type=f.content_type
  AND (a.school_id IS NULL OR a.school_id=e.school_id)
WHERE f.status IN ('queued','processing','failed') AND l.payload->'capture_file_id'=to_jsonb(f.id)
  AND l.payload->'file_asset_id'=to_jsonb(f.file_asset_id) AND l.payload->>'sha256'=f.sha256 AND l.payload->>'content_type'=f.content_type
  AND l.payload->'exam_id'=to_jsonb(e.id)`

const proxyRegistrationSQL = `
SELECT r.id::text,COALESCE(e.school_id::text,''),e.id::text,s.id::text,COALESCE(l.created_by::text,'')
FROM lease l
JOIN page_registration_run r ON r.tenant_id=l.tenant_id AND r.id=l.source_id AND r.runtime_task_id=l.id AND r.deleted_at IS NULL
JOIN capture_page p ON p.tenant_id=r.tenant_id AND p.id=r.capture_page_id AND p.submission_page_id=r.submission_page_id
  AND p.status='registration' AND p.deleted_at IS NULL
JOIN capture_batch b ON b.tenant_id=p.tenant_id AND b.id=p.capture_batch_id AND b.status<>'cancelled' AND b.deleted_at IS NULL
JOIN submission_page sp ON sp.tenant_id=p.tenant_id AND sp.id=p.submission_page_id AND sp.submission_id=p.submission_id
  AND sp.normalized_file_asset_id=r.source_file_asset_id AND sp.quality_status='passed' AND sp.deleted_at IS NULL
JOIN submission s ON s.tenant_id=sp.tenant_id AND s.id=sp.submission_id AND s.exam_id=b.exam_id AND s.deleted_at IS NULL
JOIN exam e ON e.tenant_id=s.tenant_id AND e.id=s.exam_id AND e.deleted_at IS NULL
JOIN file_asset a ON a.tenant_id=sp.tenant_id AND a.id=sp.normalized_file_asset_id AND a.exam_id=e.id
  AND a.owner_type='submission_page_normalized' AND a.owner_id=sp.id AND a.hash_sha256=r.source_sha256
  AND a.lifecycle_status='active' AND a.deleted_at IS NULL AND a.content_type='image/png'
  AND (a.school_id IS NULL OR a.school_id=e.school_id) AND (a.submission_id IS NULL OR a.submission_id=s.id)
WHERE r.processing_status IN ('processing','retryable_error') AND l.payload->'registration_run_id'=to_jsonb(r.id)
  AND l.payload->'capture_page_id'=to_jsonb(p.id) AND l.payload->'source_file_asset_id'=to_jsonb(r.source_file_asset_id)
  AND l.payload->'template_id'=to_jsonb(r.template_id) AND l.payload->>'template_content_hash'=r.template_content_hash
  AND l.payload->>'page_no'=r.page_no::text AND l.payload->'exam_id'=to_jsonb(e.id)
  AND r.id=(SELECT latest.id FROM page_registration_run latest
            WHERE latest.tenant_id=p.tenant_id AND latest.capture_page_id=p.id AND latest.deleted_at IS NULL
              AND latest.processing_status<>'invalidated' ORDER BY latest.created_at DESC,latest.id DESC LIMIT 1)`

const proxyCorrectionSQL = `
SELECT c.id::text,COALESCE(e.school_id::text,''),e.id::text,s.id::text,c.created_by::text
FROM lease l
JOIN page_registration_correction c ON c.tenant_id=l.tenant_id AND c.id=l.source_id AND c.runtime_task_id=l.id
  AND c.status='queued' AND c.expires_at > clock_timestamp() AND c.deleted_at IS NULL
JOIN capture_page p ON p.tenant_id=c.tenant_id AND p.id=c.capture_page_id AND p.revision=c.source_page_revision AND p.deleted_at IS NULL
JOIN capture_batch b ON b.tenant_id=p.tenant_id AND b.id=p.capture_batch_id AND b.status<>'cancelled' AND b.deleted_at IS NULL
JOIN submission s ON s.tenant_id=p.tenant_id AND s.id=p.submission_id AND s.exam_id=b.exam_id AND s.deleted_at IS NULL
JOIN exam e ON e.tenant_id=s.tenant_id AND e.id=s.exam_id AND e.deleted_at IS NULL
WHERE l.payload->'correction_id'=to_jsonb(c.id) AND l.payload->'capture_page_id'=to_jsonb(p.id) AND l.payload->'exam_id'=to_jsonb(e.id)`

// 旧版质检使用页面作为 owner，仍需同时核对质检记录和通用任务的同一次租约。
const proxyNormalizedPageSQL = `
SELECT p.id::text,COALESCE(e.school_id::text,''),e.id::text,s.id::text,COALESCE(l.created_by,s.collected_by)::text
FROM lease l
JOIN submission_page_quality_run q ON q.tenant_id=l.tenant_id AND q.id=l.source_id AND q.processing_status='processing'
  AND q.attempt_no=l.attempt_count AND q.lease_token=l.lease_token AND q.worker_instance_id=l.worker_instance_id
  AND q.lease_expires_at > clock_timestamp() AND q.deleted_at IS NULL
JOIN submission_page p ON p.tenant_id=q.tenant_id AND p.id=q.submission_page_id AND p.submission_id=q.submission_id
  AND p.file_asset_id=q.source_file_asset_id AND p.deleted_at IS NULL
JOIN submission s ON s.tenant_id=p.tenant_id AND s.id=p.submission_id AND s.deleted_at IS NULL
JOIN exam e ON e.tenant_id=s.tenant_id AND e.id=s.exam_id AND e.deleted_at IS NULL
WHERE l.payload->'run_id'=to_jsonb(q.id) AND l.payload->'submission_page_id'=to_jsonb(p.id)
  AND l.payload->'source_file_asset_id'=to_jsonb(p.file_asset_id)`

const proxyPaperImportSQL = `
SELECT j.id::text,COALESCE(e.school_id::text,''),e.id::text,'',r.actor_id::text
FROM lease l
JOIN paper_import_job j ON j.tenant_id=l.tenant_id AND j.id=l.source_id AND j.status='processing' AND j.deleted_at IS NULL
JOIN paper_import_run r ON r.tenant_id=j.tenant_id AND r.id=l.paper_import_run_id AND r.paper_import_id=j.id
  AND r.generation=l.paper_import_generation AND r.generation=j.current_generation
  AND r.source_revision=j.source_revision AND r.status='processing'
JOIN exam e ON e.tenant_id=j.tenant_id AND e.id=j.exam_id AND e.deleted_at IS NULL
WHERE l.task_protocol_version=2 AND l.payload->'paper_import_id'=to_jsonb(j.id) AND l.payload->'exam_id'=to_jsonb(e.id)`

const proxyOMREvidenceSQL = `
SELECT o.id::text,COALESCE(e.school_id::text,''),e.id::text,s.id::text,COALESCE(l.created_by::text,'')
FROM lease l
JOIN omr_run o ON o.tenant_id=l.tenant_id AND o.id=l.source_id AND o.runtime_task_id=l.id AND o.deleted_at IS NULL
JOIN scoring_run sr ON sr.tenant_id=o.tenant_id AND sr.id=o.scoring_run_id AND sr.status='processing' AND sr.deleted_at IS NULL
JOIN answer_segment a ON a.tenant_id=o.tenant_id AND a.id=o.answer_segment_id AND a.deleted_at IS NULL
  AND a.crop_file_asset_id=o.crop_file_asset_id AND a.crop_sha256=o.crop_sha256
JOIN submission s ON s.tenant_id=a.tenant_id AND s.id=a.submission_id AND s.exam_id=sr.exam_id AND s.deleted_at IS NULL
JOIN exam e ON e.tenant_id=s.tenant_id AND e.id=s.exam_id AND e.deleted_at IS NULL
WHERE o.status IN ('queued','processing','retryable_error') AND l.payload->'omr_run_id'=to_jsonb(o.id)
  AND l.payload->'answer_segment_id'=to_jsonb(a.id) AND l.payload->'exam_id'=to_jsonb(e.id)`

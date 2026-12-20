package files

import (
	"context"
	"database/sql"
	"errors"
)

// CleanupExpiredCaptureDecodeUploads 回收已超过签名宽限期的采集解码对象。
// 调用方使用维护连接。仍可由同一活动尝试提交的已核验对象一直保留。
func (r *Reconciler) CleanupExpiredCaptureDecodeUploads(ctx context.Context, bucket string, limit int) (int, error) {
	return r.cleanupExpiredResultUploads(ctx, captureDecodeResultUpload, bucket, limit)
}

// CleanupExpiredRegistrationUploads 回收配准运行的整页、逐题和共享组对象。
// 活跃配准尝试及已进入普通文件生命周期的对象继续由各自的提交和保留规则管理。
func (r *Reconciler) CleanupExpiredRegistrationUploads(ctx context.Context, bucket string, limit int) (int, error) {
	return r.cleanupExpiredResultUploads(ctx, registrationResultUpload, bucket, limit)
}

type resultUploadKind uint8

const (
	captureDecodeResultUpload resultUploadKind = iota
	registrationResultUpload
)

// SQL 表名和来源列只从这两类既有迁移选择。对象键和调用参数均不参与构造标识符。
func (kind resultUploadKind) cleanupSQL() (table, taskSource string) {
	switch kind {
	case captureDecodeResultUpload:
		return "capture_decode_upload_intent", `t.task_type='capture_file_decode' AND t.source_type='capture_file' AND t.source_id=wi.capture_file_id`
	case registrationResultUpload:
		// 配准事务先锁运行再锁任务。回收持任务锁后只读取运行，避免反向取锁。
		// 人工修正撤销可以恢复失效的运行。仍绑定同一活动租约时保留已核验对象。
		return "registration_upload_intent", `
t.task_type='page_registration' AND t.source_type='page_registration_run' AND t.source_id=wi.registration_run_id
AND EXISTS (
  SELECT 1 FROM page_registration_run pr
  WHERE pr.tenant_id=wi.tenant_id AND pr.id=wi.registration_run_id AND pr.runtime_task_id=t.id
    AND pr.deleted_at IS NULL
)`
	default:
		panic("unknown result upload cleanup kind")
	}
}

func (r *Reconciler) cleanupExpiredResultUploads(ctx context.Context, kind resultUploadKind, bucket string, limit int) (int, error) {
	if bucket == "" {
		return 0, ErrInvalidFile
	}
	if limit <= 0 || limit > maxWorkerUploadCleanup {
		limit = maxWorkerUploadCleanup
	}
	return r.cleanupResultUploads(ctx, kind, bucket, "", limit)
}

func (r *Reconciler) reconcileResultUploadObject(ctx context.Context, kind resultUploadKind, object ObjectInfo, repair bool) (bool, error) {
	table, _ := kind.cleanupSQL()
	var known bool
	if err := r.db.QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM `+table+` WHERE storage_bucket=$1 AND storage_key=$2
)`, object.Bucket, object.Key).Scan(&known); err != nil || !known || !repair {
		return known, err
	}
	// 迟到的 PUT 可能让已经清理过的独占键再次出现。先重新领取，再删除这个明确的键。
	_, err := r.cleanupResultUploads(ctx, kind, object.Bucket, object.Key, 1)
	return true, err
}

// 扫描时先跳过活跃已核验项，再取固定数量的候选，防止长任务排在最前面挡住其它对象。
// 领取时持任务和意图锁重读同一条件。普通资产即使正在走自己的清理流程，也保留对物理键的控制。
func resultUploadCleanupEligibleSQL(taskSource string) string {
	return `
wi.storage_bucket=$1 AND ($2='' OR wi.storage_key=$2)
AND (wi.cleaned_at IS NULL OR $2<>'')
AND wi.expires_at<=clock_timestamp()-($3 * interval '1 millisecond')
AND (wi.cleanup_retry_after IS NULL OR wi.cleanup_retry_after<=clock_timestamp())
AND (wi.status<>'committed' OR wi.file_asset_id<>wi.id)
AND (wi.status<>'verified' OR (
  t.status IN ('leased','running') AND t.lease_expires_at>clock_timestamp()
  AND ` + taskSource + `
  AND t.queue_name='page-processing' AND t.worker_service='page-processing'
  AND t.attempt_count=wi.attempt_no AND t.worker_instance_id=wi.worker_instance_id
  AND encode(sha256(convert_to(t.lease_token,'UTF8')),'hex')=wi.lease_sha256
) IS NOT TRUE)
AND NOT EXISTS (
  SELECT 1 FROM file_asset f WHERE f.storage_bucket=wi.storage_bucket AND f.storage_key=wi.storage_key AND f.deleted_at IS NULL
)`
}

type resultUploadCleanupCandidate struct {
	tenantID, taskID, id string
}

func (r *Reconciler) cleanupResultUploads(ctx context.Context, kind resultUploadKind, bucket, key string, limit int) (int, error) {
	table, taskSource := kind.cleanupSQL()
	eligible := resultUploadCleanupEligibleSQL(taskSource)
	candidates, err := r.resultUploadCleanupCandidates(ctx, table, eligible, bucket, key, limit)
	if err != nil {
		return 0, err
	}
	targets := make([]workerUploadCleanupTarget, 0, len(candidates))
	var claimErr error
	for _, candidate := range candidates {
		target, err := r.claimResultUploadCleanup(ctx, table, eligible, candidate, bucket, key)
		if err != nil {
			claimErr = err
			break
		}
		if target.id != "" {
			targets = append(targets, target)
		}
	}
	count, removeErr := r.removeWorkerUploadObjects(ctx, bucket, targets, `
UPDATE `+table+` SET cleaned_at=clock_timestamp(),cleanup_retry_after=NULL
WHERE tenant_id=$1::uuid AND id=$2::uuid AND cleanup_retry_after=$3`)
	return count, errors.Join(claimErr, removeErr)
}

func (r *Reconciler) resultUploadCleanupCandidates(ctx context.Context, table, eligible, bucket, key string, limit int) ([]resultUploadCleanupCandidate, error) {
	rows, err := r.db.QueryContext(ctx, `
SELECT wi.tenant_id::text,wi.task_id::text,wi.id::text
FROM `+table+` wi
JOIN agent_worker_task t ON t.tenant_id=wi.tenant_id AND t.id=wi.task_id
WHERE `+eligible+`
ORDER BY wi.expires_at,wi.id LIMIT $4`, bucket, key, workerUploadCleanupGrace.Milliseconds(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	targets := make([]resultUploadCleanupCandidate, 0, limit)
	for rows.Next() {
		var candidate resultUploadCleanupCandidate
		if err := rows.Scan(&candidate.tenantID, &candidate.taskID, &candidate.id); err != nil {
			return nil, err
		}
		targets = append(targets, candidate)
	}
	return targets, rows.Err()
}

func (r *Reconciler) claimResultUploadCleanup(ctx context.Context, table, eligible string, candidate resultUploadCleanupCandidate, bucket, key string) (workerUploadCleanupTarget, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return workerUploadCleanupTarget{}, err
	}
	defer tx.Rollback()

	// 领域结果也先锁任务再锁意图。跳过正在续租或提交的行，持锁后用新快照和数据库时钟确认当前状态。
	var id string
	err = tx.QueryRowContext(ctx, `
WITH locked_task AS MATERIALIZED (
  SELECT tenant_id,id FROM agent_worker_task WHERE tenant_id=$1::uuid AND id=$2::uuid FOR NO KEY UPDATE SKIP LOCKED
)
SELECT wi.id::text FROM locked_task t
JOIN `+table+` wi ON wi.tenant_id=t.tenant_id AND wi.task_id=t.id
WHERE wi.id=$3::uuid FOR UPDATE OF wi SKIP LOCKED`, candidate.tenantID, candidate.taskID, candidate.id).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return workerUploadCleanupTarget{}, nil
	}
	if err != nil {
		return workerUploadCleanupTarget{}, err
	}
	var target workerUploadCleanupTarget
	err = tx.QueryRowContext(ctx, `
UPDATE `+table+` wi
SET status=CASE WHEN wi.status IN ('pending','verified') THEN 'expired' ELSE wi.status END,
    expired_at=CASE WHEN wi.status IN ('pending','verified') THEN clock_timestamp() ELSE wi.expired_at END,
    cleanup_retry_after=clock_timestamp()+($5 * interval '1 millisecond')
FROM agent_worker_task t
WHERE t.tenant_id=wi.tenant_id AND t.id=wi.task_id AND wi.id=$4::uuid
AND `+eligible+`
RETURNING wi.id::text,wi.tenant_id::text,wi.storage_key,wi.cleanup_retry_after`,
		bucket, key, workerUploadCleanupGrace.Milliseconds(), id, workerUploadCleanupRetry.Milliseconds()).
		Scan(&target.id, &target.tenantID, &target.key, &target.retryAfter)
	if errors.Is(err, sql.ErrNoRows) {
		return workerUploadCleanupTarget{}, nil
	}
	if err != nil {
		return workerUploadCleanupTarget{}, err
	}
	if err := tx.Commit(); err != nil {
		return workerUploadCleanupTarget{}, err
	}
	return target, nil
}

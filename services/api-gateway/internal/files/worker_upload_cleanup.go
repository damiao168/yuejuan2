package files

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 已开始的 PUT 可能晚于签名截止。只在宽限期后删除独占对象键，回收失败时保留意图供重试。
const workerUploadCleanupGrace = 5 * time.Minute
const workerUploadCleanupRetry = 15 * time.Minute
const maxWorkerUploadCleanup = 100

type workerUploadCleanupTarget struct {
	id, tenantID, key string
	retryAfter        time.Time
}

// CleanupExpiredWorkerUploads 只回收指定桶中未提交或已被并行去重复用的对象。
// 先提交失效和领取状态，再访问 MinIO。调用方应使用维护数据库作用域。
func (r *Reconciler) CleanupExpiredWorkerUploads(ctx context.Context, bucket string, limit int) (int, error) {
	if bucket == "" {
		return 0, ErrInvalidFile
	}
	if limit <= 0 || limit > maxWorkerUploadCleanup {
		limit = maxWorkerUploadCleanup
	}
	return r.cleanupWorkerUploads(ctx, bucket, "", limit)
}

func (r *Reconciler) reconcileWorkerUploadObject(ctx context.Context, object ObjectInfo, repair bool) (bool, error) {
	parts := strings.SplitN(object.Key, "/", 4)
	if len(parts) != 4 || parts[0] != "tenant" {
		return false, nil
	}
	switch parts[2] {
	case "capture-worker-upload":
		return r.reconcileResultUploadObject(ctx, captureDecodeResultUpload, object, repair)
	case "registration-worker-upload":
		return r.reconcileResultUploadObject(ctx, registrationResultUpload, object, repair)
	case "worker-upload":
	default:
		return false, nil
	}
	// 直传对象可能已落盘但还没有文件资产。使用持久意图区分活跃上传、迟到对象与未知孤儿。
	var known bool
	if err := r.db.QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM worker_file_upload_intent WHERE storage_bucket=$1 AND storage_key=$2
)`, object.Bucket, object.Key).Scan(&known); err != nil || !known || !repair {
		return known, err
	}
	_, err := r.cleanupWorkerUploads(ctx, object.Bucket, object.Key, 1)
	return true, err
}

func (r *Reconciler) cleanupWorkerUploads(ctx context.Context, bucket, key string, limit int) (int, error) {
	targets, err := r.claimWorkerUploadCleanup(ctx, bucket, key, limit)
	if err != nil {
		return 0, err
	}
	return r.removeWorkerUploadObjects(ctx, bucket, targets, `
UPDATE worker_file_upload_intent SET cleaned_at=clock_timestamp(),cleanup_retry_after=NULL
WHERE tenant_id=$1::uuid AND id=$2::uuid AND cleanup_retry_after=$3`)
}

func (r *Reconciler) removeWorkerUploadObjects(ctx context.Context, bucket string, targets []workerUploadCleanupTarget, finishSQL string) (int, error) {
	count := 0
	var cleanupErr error
	for _, target := range targets {
		err := r.objects.Remove(ctx, bucket, target.key)
		if err != nil && !errors.Is(err, ErrObjectNotFound) {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("reclaim worker upload %s: %w", target.id, err))
			continue
		}
		// 已超出领取窗口的旧回收者不能清除新回收者的进度。重复删除独占对象键是幂等的。
		result, err := r.db.ExecContext(ctx, finishSQL,
			target.tenantID, target.id, target.retryAfter)
		if err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		n, err := result.RowsAffected()
		cleanupErr = errors.Join(cleanupErr, err)
		count += int(n)
	}
	return count, cleanupErr
}

func (r *Reconciler) claimWorkerUploadCleanup(ctx context.Context, bucket, key string, limit int) ([]workerUploadCleanupTarget, error) {
	// 提交同样持有意图行锁。领取时把 pending 改为 expired，提交后才能删除存储对象。
	// key 非空时巡检发现了迟到对象，可再次回收已清理过的对应意图。
	rows, err := r.db.QueryContext(ctx, `
WITH candidates AS (
  SELECT wi.id
  FROM worker_file_upload_intent wi
  WHERE wi.storage_bucket=$1 AND ($2='' OR wi.storage_key=$2)
    AND (wi.cleaned_at IS NULL OR $2<>'')
    AND wi.expires_at<=clock_timestamp()-($4 * interval '1 millisecond')
    AND (wi.status<>'committed' OR wi.file_asset_id<>wi.id)
    AND (wi.cleanup_retry_after IS NULL OR wi.cleanup_retry_after<=clock_timestamp())
    AND NOT EXISTS (
      SELECT 1 FROM file_asset f WHERE f.storage_bucket=wi.storage_bucket AND f.storage_key=wi.storage_key AND f.deleted_at IS NULL
    )
  ORDER BY wi.expires_at,wi.id LIMIT $3 FOR UPDATE OF wi SKIP LOCKED
)
UPDATE worker_file_upload_intent wi
SET status=CASE WHEN wi.status='pending' THEN 'expired' ELSE wi.status END,
    cleanup_retry_after=clock_timestamp()+($5 * interval '1 millisecond')
FROM candidates c WHERE wi.id=c.id
RETURNING wi.id::text,wi.tenant_id::text,wi.storage_key,wi.cleanup_retry_after`,
		bucket, key, limit, workerUploadCleanupGrace.Milliseconds(), workerUploadCleanupRetry.Milliseconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	targets := make([]workerUploadCleanupTarget, 0, limit)
	for rows.Next() {
		var target workerUploadCleanupTarget
		if err := rows.Scan(&target.id, &target.tenantID, &target.key, &target.retryAfter); err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, rows.Err()
}

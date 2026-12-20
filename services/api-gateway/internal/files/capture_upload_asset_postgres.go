package files

import (
	"context"
	"database/sql"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/jackc/pgx/v5/pgconn"
)

// ErrCaptureUploadLeaseConflict 表示会话与待变更资产不匹配，或完成租约当前不可用。
var ErrCaptureUploadLeaseConflict = errors.New("capture upload asset lease conflict")

// ActivateCaptureUpload 用完成租约保护已校验采集对象的激活。
func (s *PostgresStore) ActivateCaptureUpload(ctx context.Context, tenantID, id string, revision int64, uploadID, token string) (FileAsset, error) {
	return s.transitionCaptureUploadAsset(ctx, tenantID, id, revision, uploadID, token,
		assetTransition{from: []string{LifecyclePendingUpload, LifecycleUploadFailed}, to: LifecycleActive})
}

// MarkCaptureUploadFailed 只允许当前完成租约记录其对象写入失败。
func (s *PostgresStore) MarkCaptureUploadFailed(ctx context.Context, tenantID, id string, revision int64, uploadID, token, detail string) (FileAsset, error) {
	return s.transitionCaptureUploadAsset(ctx, tenantID, id, revision, uploadID, token,
		assetTransition{from: []string{LifecyclePendingUpload}, to: LifecycleUploadFailed, detail: detail})
}

func (s *PostgresStore) transitionCaptureUploadAsset(ctx context.Context, tenantID, id string, revision int64, uploadID, token string, change assetTransition) (FileAsset, error) {
	if !db.IsCanonicalUUID(id) || !db.IsCanonicalUUID(uploadID) || !db.IsCanonicalUUID(token) {
		return FileAsset{}, ErrCaptureUploadLeaseConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FileAsset{}, err
	}
	defer tx.Rollback()
	// 文件引用触发器使用对象键锁。与删除保持同一顺序，先尝试锁对象键，再锁业务行。
	var bucket, key string
	var objectLocked bool
	err = tx.QueryRowContext(ctx, `
SELECT storage_bucket,storage_key,pg_try_advisory_xact_lock(hashtextextended(storage_bucket||':'||storage_key,81701))
FROM file_asset WHERE tenant_id=$1::uuid AND id=$2::uuid AND owner_type='capture_batch' AND deleted_at IS NULL`,
		tenantID, id).Scan(&bucket, &key, &objectLocked)
	if errors.Is(err, sql.ErrNoRows) {
		return FileAsset{}, ErrCaptureUploadLeaseConflict
	}
	if err != nil {
		return FileAsset{}, err
	}
	if !objectLocked {
		return FileAsset{}, ErrCaptureUploadLeaseConflict
	}
	// 对象操作在事务外。锁住会话直到资产更新提交，避免在租约核对和状态写入之间被接管。
	// 锁住业务行时重新比较对象键。登记和取消可能已持有批次锁，遇忙时返回冲突。
	var locked int
	err = tx.QueryRowContext(ctx, `
SELECT 1
FROM capture_upload_session s
JOIN file_asset f ON f.tenant_id=s.tenant_id AND f.owner_type='capture_batch'
  AND f.owner_id=s.capture_batch_id AND f.exam_id=s.exam_id
  AND f.size_bytes=s.total_size AND f.hash_sha256=s.expected_sha256 AND f.content_type=s.content_type
WHERE s.tenant_id=$1::uuid AND f.id=$2::uuid AND f.deleted_at IS NULL
  AND s.id=$3::uuid AND s.status='finalizing' AND s.completion_token=$4::uuid
  AND s.completion_lease_until>clock_timestamp() AND f.storage_bucket=$5 AND f.storage_key=$6
FOR UPDATE OF s NOWAIT FOR NO KEY UPDATE OF f NOWAIT`, tenantID, id, uploadID, token, bucket, key).Scan(&locked)
	var pgErr *pgconn.PgError
	if errors.Is(err, sql.ErrNoRows) || (errors.As(err, &pgErr) && pgErr.Code == "55P03") {
		return FileAsset{}, ErrCaptureUploadLeaseConflict
	}
	if err != nil {
		return FileAsset{}, err
	}
	asset, err := transitionAsset(ctx, tx, tenantID, id, revision, change)
	if err != nil {
		return FileAsset{}, err
	}
	if err := tx.Commit(); err != nil {
		return FileAsset{}, err
	}
	return asset, nil
}

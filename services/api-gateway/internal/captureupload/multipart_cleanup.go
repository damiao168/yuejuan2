package captureupload

import (
	"context"
	"database/sql"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/files"
)

type multipartCleanupCandidate struct {
	tenantID string
	uploadID string
	ref      files.MultipartUploadRef
}

type MultipartAborter interface {
	AbortMultipart(context.Context, files.MultipartUploadRef) error
}

// CleanupLegacyUploads 清理七天内未推进的旧分块。保留会话和失败原因供收卷检查及工作站查询。
func (s *PostgresStore) CleanupLegacyUploads(ctx context.Context, limit int) (int, error) {
	// 同一个短事务锁住待处理会话，停止续传后才删除分块，避免客户端读到仍可写的空会话。
	result, err := s.db.ExecContext(ctx, `
WITH candidate AS MATERIALIZED (
  SELECT s.tenant_id, s.id
  FROM capture_upload_session s
  WHERE s.updated_at <= statement_timestamp()-interval '7 days'
    AND s.status IN ('uploading','finalizing')
    AND (s.status='uploading' OR s.completion_lease_until <= statement_timestamp())
    AND NOT EXISTS (
      SELECT 1 FROM capture_upload_multipart m WHERE m.tenant_id=s.tenant_id AND m.capture_upload_session_id=s.id
    )
  ORDER BY s.updated_at, s.id
  LIMIT $1 FOR UPDATE OF s SKIP LOCKED
), expired AS (
  UPDATE capture_upload_session s
  SET status='failed', error_code='upload_expired', completion_token=NULL, completion_lease_until=NULL, updated_at=now()
  FROM candidate c
  WHERE s.tenant_id=c.tenant_id AND s.id=c.id
  RETURNING s.tenant_id, s.id
)
DELETE FROM capture_upload_chunk p USING expired e
WHERE p.tenant_id=e.tenant_id AND p.capture_upload_session_id=e.id
`, min(max(limit, 0), 100))
	if err != nil {
		return 0, err
	}
	rows, err := result.RowsAffected()
	return int(rows), err
}

// CleanupNativeUploads 先停用过期会话，再在事务外取消未合并分片。已合并对象交给文件资产和巡检管理。
// 保留会话终态，收卷继续显示未解决的缺件，已完成会话的正常回执也不会被移除。
func (s *PostgresStore) CleanupNativeUploads(ctx context.Context, aborter MultipartAborter, limit int) (int, error) {
	cleaned := 0
	for range min(max(limit, 0), 100) {
		candidate, err := s.claimNativeCleanup(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return cleaned, err
		}
		if candidate.ref.ID != "" {
			if err := aborter.AbortMultipart(ctx, candidate.ref); err != nil {
				return cleaned, err
			}
		}
		if err := retireNativeParts(ctx, s.db, candidate.tenantID, candidate.uploadID); err != nil {
			return cleaned, err
		}
		cleaned++
	}
	return cleaned, nil
}

func (s *PostgresStore) claimNativeCleanup(ctx context.Context) (multipartCleanupCandidate, error) {
	var candidate multipartCleanupCandidate
	// 独占会话行是原有登记和取消的共同边界。短期重试间隔避免 MinIO 故障时多实例反复领取同一项。
	err := s.db.QueryRowContext(ctx, `
WITH candidate AS MATERIALIZED (
  SELECT m.tenant_id, m.capture_upload_session_id, s.status
  FROM capture_upload_multipart m
  JOIN capture_upload_session s ON s.tenant_id=m.tenant_id AND s.id=m.capture_upload_session_id
  WHERE m.retired_at IS NULL
    AND (m.cleanup_retry_after IS NULL OR m.cleanup_retry_after <= statement_timestamp())
    AND (s.status='failed' OR (
      m.created_at <= statement_timestamp()-interval '7 days' AND
      (s.status='uploading' OR (s.status='finalizing' AND s.completion_lease_until <= statement_timestamp()))
    ))
  ORDER BY m.created_at, m.capture_upload_session_id
  LIMIT 1 FOR UPDATE OF s,m SKIP LOCKED
), expired AS (
  UPDATE capture_upload_session s
  SET status='failed', error_code='multipart_expired', completion_token=NULL, completion_lease_until=NULL, updated_at=now()
  FROM candidate c
  WHERE s.tenant_id=c.tenant_id AND s.id=c.capture_upload_session_id AND c.status<>'failed'
  RETURNING s.id
)
UPDATE capture_upload_multipart m
SET cleanup_retry_after=statement_timestamp()+interval '15 minutes'
FROM candidate c
WHERE m.tenant_id=c.tenant_id AND m.capture_upload_session_id=c.capture_upload_session_id
  AND (c.status='failed' OR EXISTS (SELECT 1 FROM expired))
RETURNING m.tenant_id::text, m.capture_upload_session_id::text, m.storage_bucket, m.storage_key, COALESCE(m.storage_upload_id, '')
`).Scan(&candidate.tenantID, &candidate.uploadID, &candidate.ref.Bucket, &candidate.ref.Key, &candidate.ref.ID)
	return candidate, err
}

func retireNativeParts(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, tenantID, uploadID string) error {
	_, err := q.ExecContext(ctx, `
WITH retired AS (
  UPDATE capture_upload_multipart SET retired_at=COALESCE(retired_at, clock_timestamp()), cleanup_retry_after=NULL
  WHERE tenant_id=$1::uuid AND capture_upload_session_id=$2::uuid
  RETURNING tenant_id, capture_upload_session_id
)
DELETE FROM capture_upload_part p USING retired r
WHERE p.tenant_id=r.tenant_id AND p.capture_upload_session_id=r.capture_upload_session_id
`, tenantID, uploadID)
	return err
}

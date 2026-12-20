package captureupload

import (
	"context"
	"database/sql"
	"errors"
)

// LegacyUploadDrainStatus 只描述数据库快照中的旧上传，部署和回退镜像由运维另外核对。
type LegacyUploadDrainStatus struct {
	UploadingSessions  int64 `json:"legacy_uploading_sessions"`
	FinalizingSessions int64 `json:"legacy_finalizing_sessions"`
	ChunkRows          int64 `json:"legacy_chunk_rows"`
	PayloadBytes       int64 `json:"legacy_payload_bytes"`
}

// Drained 表示检查时无可续传旧会话，旧分块表也为空。
func (s LegacyUploadDrainStatus) Drained() bool {
	return s.UploadingSessions == 0 && s.FinalizingSessions == 0 && s.ChunkRows == 0
}

// LegacyUploadDrainStatus 供数据库维护命令在主库检查所有租户。调用方须使用维护连接，事务结束后结果可能变化。
func (s *PostgresStore) LegacyUploadDrainStatus(ctx context.Context) (LegacyUploadDrainStatus, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return LegacyUploadDrainStatus{}, err
	}
	defer tx.Rollback()
	var inRecovery bool
	if err := tx.QueryRowContext(ctx, `SELECT pg_catalog.pg_is_in_recovery()`).Scan(&inRecovery); err != nil {
		return LegacyUploadDrainStatus{}, err
	}
	if inRecovery {
		return LegacyUploadDrainStatus{}, errors.New("capture upload drain check requires the PostgreSQL primary")
	}
	// 维护角色须看到所有 MinIO 登记，才能区分原生与旧会话。作用域仅在这个只读事务内生效。
	if _, err := tx.ExecContext(ctx, `SET LOCAL edugrade.tenant_id = 'maintenance'`); err != nil {
		return LegacyUploadDrainStatus{}, err
	}
	// 尚未上传首片或完成租约已过期的会话仍可续传。终态下的异常残片也计入总量。
	// 一条查询读取同一快照，只按分片行的大小元数据计数。
	var status LegacyUploadDrainStatus
	err = tx.QueryRowContext(ctx, `
WITH pending AS (
  SELECT count(*) FILTER (WHERE s.status='uploading') AS uploading,
         count(*) FILTER (WHERE s.status='finalizing') AS finalizing
  FROM public.capture_upload_session s
  WHERE s.status IN ('uploading','finalizing')
    AND NOT EXISTS (
      SELECT 1 FROM public.capture_upload_multipart m
      WHERE m.tenant_id=s.tenant_id AND m.capture_upload_session_id=s.id
    )
), chunks AS (
  SELECT count(*) AS rows, COALESCE(sum(size_bytes), 0) AS bytes
  FROM public.capture_upload_chunk
)
SELECT pending.uploading, pending.finalizing, chunks.rows, chunks.bytes
FROM pending CROSS JOIN chunks
`).Scan(&status.UploadingSessions, &status.FinalizingSessions, &status.ChunkRows, &status.PayloadBytes)
	if err != nil {
		return LegacyUploadDrainStatus{}, err
	}
	if err := tx.Commit(); err != nil {
		return LegacyUploadDrainStatus{}, err
	}
	return status, nil
}

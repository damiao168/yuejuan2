package captureupload

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/files"
)

func (s *PostgresStore) InitNative(ctx context.Context, tenantID, _ string, input InitInput, chunkSize int64, target files.MultipartUploadRef) (Session, bool, error) {
	if target.Bucket == "" || !strings.HasPrefix(target.Key, "tenant/"+tenantID+"/files/") || target.ID != "" || chunkSize != NativeMultipartChunkSize ||
		input.Size <= 0 || input.Size > chunkSize*10000 {
		return Session{}, false, ErrInvalidInput
	}
	return s.init(ctx, tenantID, input, chunkSize, target)
}

func (s *PostgresStore) BindNativeUpload(ctx context.Context, tenantID, uploadID, storageUploadID string) (Session, error) {
	if !isCanonicalUploadID(uploadID) || strings.TrimSpace(storageUploadID) == "" || len(storageUploadID) > 1024 {
		return Session{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, err
	}
	defer tx.Rollback()
	session, err := lockNativeSession(ctx, tx, tenantID, uploadID)
	if err != nil {
		return Session{}, err
	}
	if session.Multipart.ID == "" {
		// 会话锁保证同一目的键只绑定一个上传 ID。调用方可以中止未被选中的尝试。
		_, err = tx.ExecContext(ctx, `
UPDATE capture_upload_multipart SET storage_upload_id=$3
WHERE tenant_id=$1::uuid AND capture_upload_session_id=$2::uuid
`, tenantID, uploadID, storageUploadID)
		if err != nil {
			return Session{}, err
		}
		session.Multipart.ID = storageUploadID
	}
	if err := tx.Commit(); err != nil {
		return Session{}, err
	}
	return session, nil
}

func (s *PostgresStore) ReserveNativePart(ctx context.Context, tenantID, uploadID string, offset int64, part files.MultipartPartReceipt) (Session, bool, error) {
	if !isCanonicalUploadID(uploadID) {
		return Session{}, false, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, false, err
	}
	defer tx.Rollback()
	session, err := lockNativeSession(ctx, tx, tenantID, uploadID)
	if err != nil {
		return Session{}, false, err
	}
	if !validNativePart(session, offset, part) || offset > session.ConfirmedOffset {
		return Session{}, false, ErrConflict
	}
	// 分片编号一旦预留，就只能用同位置、长度与摘要重试。MinIO 请求在事务结束后执行。
	var etag sql.NullString
	err = readNativePart(ctx, tx, tenantID, uploadID, offset, part, &etag)
	switch {
	case errors.Is(err, sql.ErrNoRows) && offset == session.ConfirmedOffset:
		_, err = tx.ExecContext(ctx, `
INSERT INTO capture_upload_part (tenant_id, capture_upload_session_id, part_number, offset_bytes, size_bytes, chunk_sha256)
VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6)
`, tenantID, uploadID, part.Number, offset, part.SizeBytes, part.SHA256)
	case errors.Is(err, sql.ErrNoRows):
		return Session{}, false, ErrConflict
	}
	if err != nil {
		return Session{}, false, err
	}
	if offset < session.ConfirmedOffset && !etag.Valid {
		return Session{}, false, ErrConflict
	}
	if err := tx.Commit(); err != nil {
		return Session{}, false, err
	}
	return session, !etag.Valid, nil
}

func (s *PostgresStore) ConfirmNativePart(ctx context.Context, tenantID, uploadID string, offset int64, part files.MultipartPartReceipt) (Session, error) {
	if !isCanonicalUploadID(uploadID) {
		return Session{}, ErrNotFound
	}
	if strings.TrimSpace(part.ETag) == "" || len(part.ETag) > 256 {
		return Session{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, err
	}
	defer tx.Rollback()
	session, err := lockNativeSession(ctx, tx, tenantID, uploadID)
	if err != nil {
		return Session{}, err
	}
	if !validNativePart(session, offset, part) || offset > session.ConfirmedOffset {
		return Session{}, ErrConflict
	}
	var storedETag sql.NullString
	if err := readNativePart(ctx, tx, tenantID, uploadID, offset, part, &storedETag); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Session{}, ErrConflict
		}
		return Session{}, err
	}
	if offset < session.ConfirmedOffset {
		if !storedETag.Valid || storedETag.String != part.ETag {
			return Session{}, ErrConflict
		}
		return session, tx.Commit()
	}

	// 偏移与 ETag 必须一起提交。事务回滚后，客户端仍从同一字节重发同一分片。
	_, err = tx.ExecContext(ctx, `
UPDATE capture_upload_part SET etag=$4
WHERE tenant_id=$1::uuid AND capture_upload_session_id=$2::uuid AND part_number=$3
`, tenantID, uploadID, part.Number, part.ETag)
	if err != nil {
		return Session{}, err
	}
	updated, err := scanSession(tx.QueryRowContext(ctx, `
UPDATE capture_upload_session
SET confirmed_offset=confirmed_offset+$3, updated_at=now(), error_code=NULL
WHERE tenant_id=$1::uuid AND id=$2::uuid AND confirmed_offset=$4 AND status='uploading'
RETURNING `+sessionColumns, tenantID, uploadID, part.SizeBytes, offset))
	if err != nil {
		return Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return Session{}, err
	}
	return updated, nil
}

func (s *PostgresStore) NativeParts(ctx context.Context, tenantID, uploadID, completionToken string) ([]files.MultipartPartReceipt, error) {
	if !isCanonicalUploadID(uploadID) || !isCanonicalUploadID(completionToken) {
		return nil, ErrConflict
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT p.part_number, p.size_bytes, p.etag, p.chunk_sha256
FROM capture_upload_part p
JOIN capture_upload_session s ON s.tenant_id=p.tenant_id AND s.id=p.capture_upload_session_id
WHERE p.tenant_id=$1::uuid AND p.capture_upload_session_id=$2::uuid AND p.etag IS NOT NULL
  AND s.status='finalizing' AND s.completion_token=$3::uuid AND s.completion_lease_until>clock_timestamp()
ORDER BY p.part_number
`, tenantID, uploadID, completionToken)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var parts []files.MultipartPartReceipt
	for rows.Next() {
		var part files.MultipartPartReceipt
		if err := rows.Scan(&part.Number, &part.SizeBytes, &part.ETag, &part.SHA256); err != nil {
			return nil, err
		}
		parts = append(parts, part)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		return nil, ErrConflict
	}
	return parts, nil
}

func lockNativeSession(ctx context.Context, tx *sql.Tx, tenantID, uploadID string) (Session, error) {
	session, found, err := getSessionForUpdate(ctx, tx, tenantID, "id=$2::uuid", uploadID)
	if err != nil {
		return Session{}, err
	}
	if !found {
		return Session{}, ErrNotFound
	}
	if session.Status != "uploading" || session.Multipart.Key == "" {
		return Session{}, ErrConflict
	}
	return session, nil
}

func validNativePart(session Session, offset int64, part files.MultipartPartReceipt) bool {
	if session.Multipart.ID == "" || session.ChunkSize != NativeMultipartChunkSize ||
		offset < 0 || offset >= session.Size || offset%session.ChunkSize != 0 ||
		part.Number < 1 || part.Number > 10000 || int64(part.Number) != offset/session.ChunkSize+1 ||
		part.SizeBytes != min(session.ChunkSize, session.Size-offset) {
		return false
	}
	decoded, err := hex.DecodeString(part.SHA256)
	return err == nil && len(decoded) == 32 && part.SHA256 == strings.ToLower(part.SHA256)
}

func readNativePart(ctx context.Context, tx *sql.Tx, tenantID, uploadID string, offset int64, part files.MultipartPartReceipt, etag *sql.NullString) error {
	var storedOffset, storedSize int64
	var storedHash string
	err := tx.QueryRowContext(ctx, `
SELECT offset_bytes, size_bytes, chunk_sha256, etag FROM capture_upload_part
WHERE tenant_id=$1::uuid AND capture_upload_session_id=$2::uuid AND part_number=$3
`, tenantID, uploadID, part.Number).Scan(&storedOffset, &storedSize, &storedHash, etag)
	if err == nil && (storedOffset != offset || storedSize != part.SizeBytes || storedHash != part.SHA256) {
		return ErrConflict
	}
	return err
}

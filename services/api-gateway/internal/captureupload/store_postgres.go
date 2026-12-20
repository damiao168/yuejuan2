package captureupload

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"github.com/google/uuid"
)

type PostgresStore struct {
	db *sql.DB
}

func NewPostgresStore(db *sql.DB) *PostgresStore {
	return &PostgresStore{db: db}
}

const sessionColumns = `
id::text, tenant_id::text, exam_id::text, capture_batch_id::text,
idempotency_key, original_name, content_type, expected_sha256, total_size,
chunk_size, confirmed_offset, status, COALESCE(file_asset_id::text, ''),
COALESCE(capture_file_id::text, ''), COALESCE(error_code, ''), created_at, completed_at, COALESCE(completion_token::text, ''), COALESCE(completion_lease_until, 'epoch'::timestamptz),
(SELECT json_build_array(m.storage_bucket, m.storage_key, COALESCE(m.storage_upload_id, ''))
 FROM capture_upload_multipart m
 WHERE m.tenant_id=capture_upload_session.tenant_id AND m.capture_upload_session_id=capture_upload_session.id)`

func (s *PostgresStore) Init(ctx context.Context, tenantID, _ string, input InitInput, chunkSize int64) (Session, bool, error) {
	return s.init(ctx, tenantID, input, chunkSize, files.MultipartUploadRef{})
}

func (s *PostgresStore) init(ctx context.Context, tenantID string, input InitInput, chunkSize int64, target files.MultipartUploadRef) (Session, bool, error) {
	if !isCanonicalUploadID(input.BatchID) || !isCanonicalUploadID(input.ExamID) {
		return Session{}, false, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	session, found, err := getSessionForUpdate(ctx, tx, tenantID, "capture_batch_id=$2::uuid AND idempotency_key = $3", input.BatchID, input.IdempotencyKey)
	if err != nil {
		return Session{}, false, err
	}
	if found {
		if session.ExamID != input.ExamID || session.SHA256 != input.SHA256 || session.Size != input.Size || session.ContentType != input.MIME {
			return Session{}, false, ErrConflict
		}
		if err := tx.Commit(); err != nil {
			return Session{}, false, err
		}
		return session, true, nil
	}

	// 登记文件先锁批次，再由触发器取得考试锁。初始化须提前取得外键所需的批次锁，
	// 避免 INSERT 触发器先锁考试，随后外键检查反向等待同一批次。
	var batchStatus string
	err = tx.QueryRowContext(ctx, `
SELECT status FROM capture_batch
WHERE tenant_id=$1 AND id=$2::uuid AND exam_id=$3::uuid AND deleted_at IS NULL
FOR KEY SHARE
`, tenantID, input.BatchID, input.ExamID).Scan(&batchStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, false, ErrNotFound
	}
	if err != nil {
		return Session{}, false, err
	}
	if batchStatus == "completed" || batchStatus == "cancelled" {
		return Session{}, false, ErrConflict
	}

	row := tx.QueryRowContext(ctx, `
INSERT INTO capture_upload_session (
  id, tenant_id, exam_id, capture_batch_id, idempotency_key, original_name,
  content_type, expected_sha256, total_size, chunk_size, confirmed_offset, status
)
VALUES ($1, $2, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10, 0, 'uploading')
RETURNING `+sessionColumns, uuid.NewString(), tenantID, input.ExamID, input.BatchID, input.IdempotencyKey, input.Filename, input.MIME, input.SHA256, input.Size, chunkSize)
	created, err := scanSession(row)
	if err != nil {
		// 查询和插入之间，另一个并发幂等初始化可能已先完成。释放本事务后重新读取其不可变约定，不要递归调用并保留第一个事务。
		if isUniqueViolation(err) {
			_ = tx.Rollback()
			current, readErr := s.findByIdempotency(ctx, tenantID, input.BatchID, input.IdempotencyKey)
			if readErr != nil {
				return Session{}, false, readErr
			}
			if current.ExamID != input.ExamID || current.SHA256 != input.SHA256 || current.Size != input.Size || current.ContentType != input.MIME {
				return Session{}, false, ErrConflict
			}
			return current, true, nil
		}
		return Session{}, false, err
	}
	if target.Key != "" {
		// 先提交会话与独占对象键。后续即使 MinIO 初始化回执丢失，也不能把其他会话的键拿来重试。
		if _, err := tx.ExecContext(ctx, `
INSERT INTO capture_upload_multipart (tenant_id, capture_upload_session_id, storage_bucket, storage_key)
VALUES ($1::uuid, $2::uuid, $3, $4)
`, tenantID, created.ID, target.Bucket, target.Key); err != nil {
			return Session{}, false, err
		}
		created.Multipart = target
	}
	if err := tx.Commit(); err != nil {
		return Session{}, false, err
	}
	return created, false, nil
}

func (s *PostgresStore) findByIdempotency(ctx context.Context, tenantID, batchID, idempotencyKey string) (Session, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT `+sessionColumns+` FROM capture_upload_session
WHERE tenant_id=$1 AND capture_batch_id=$2::uuid AND idempotency_key=$3
`, tenantID, batchID, idempotencyKey)
	return scanSession(row)
}

func (s *PostgresStore) Get(ctx context.Context, tenantID, uploadID string) (Session, error) {
	if !isCanonicalUploadID(uploadID) {
		return Session{}, ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM capture_upload_session WHERE tenant_id=$1 AND id=$2::uuid`, tenantID, uploadID)
	return scanSession(row)
}

func (s *PostgresStore) AppendChunk(ctx context.Context, tenantID, uploadID string, input ChunkInput) (Session, error) {
	if !isCanonicalUploadID(uploadID) {
		return Session{}, ErrNotFound
	}
	// 锁住会话并把分块与确认偏移一起提交，避免客户端看到尚未持久化的进度。
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, err
	}
	defer func() { _ = tx.Rollback() }()
	session, found, err := getSessionForUpdate(ctx, tx, tenantID, "id=$2::uuid", uploadID)
	if err != nil {
		return Session{}, err
	}
	if !found {
		return Session{}, ErrNotFound
	}
	if session.Status != "uploading" || session.Multipart.Key != "" {
		return Session{}, ErrConflict
	}
	if input.Offset < session.ConfirmedOffset {
		var existingHash string
		var existingSize int
		err := tx.QueryRowContext(ctx, `
SELECT chunk_sha256, size_bytes FROM capture_upload_chunk
WHERE tenant_id=$1 AND capture_upload_session_id=$2::uuid AND offset_bytes=$3
`, tenantID, uploadID, input.Offset).Scan(&existingHash, &existingSize)
		if err == nil && existingHash == input.SHA256 && existingSize == len(input.Data) {
			if err := tx.Commit(); err != nil {
				return Session{}, err
			}
			return session, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Session{}, err
		}
		return Session{}, ErrConflict
	}
	if input.Offset != session.ConfirmedOffset || input.Offset+int64(len(input.Data)) > session.Size {
		return Session{}, ErrConflict
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO capture_upload_chunk (tenant_id, capture_upload_session_id, offset_bytes, size_bytes, chunk_sha256, payload)
VALUES ($1, $2::uuid, $3, $4, $5, $6)
`, tenantID, uploadID, input.Offset, len(input.Data), input.SHA256, input.Data); err != nil {
		if isUniqueViolation(err) {
			return Session{}, ErrConflict
		}
		return Session{}, err
	}
	row := tx.QueryRowContext(ctx, `
UPDATE capture_upload_session
SET confirmed_offset=confirmed_offset+$3, updated_at=now(), error_code=NULL
WHERE tenant_id=$1 AND id=$2::uuid AND confirmed_offset=$4 AND status='uploading'
RETURNING `+sessionColumns, tenantID, uploadID, len(input.Data), input.Offset)
	updated, err := scanSession(row)
	if err != nil {
		return Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return Session{}, err
	}
	return updated, nil
}

func (s *PostgresStore) BeginComplete(ctx context.Context, tenantID, uploadID string) (Session, bool, error) {
	if !isCanonicalUploadID(uploadID) {
		return Session{}, false, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	session, found, err := getSessionForUpdate(ctx, tx, tenantID, "id=$2::uuid", uploadID)
	if err != nil {
		return Session{}, false, err
	}
	if !found {
		return Session{}, false, ErrNotFound
	}
	if session.Status == "completed" {
		if err := tx.Commit(); err != nil {
			return Session{}, false, err
		}
		return session, false, nil
	}
	// 所有实例以数据库时钟判断租约，避免服务器时钟偏差导致提前接管。
	var databaseNow time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&databaseNow); err != nil {
		return Session{}, false, err
	}
	if (session.Status == "finalizing" && session.CompletionLeaseUntil.After(databaseNow)) || session.Status == "failed" {
		return Session{}, false, ErrConflict
	}
	if (session.Status != "uploading" && session.Status != "finalizing") || session.ConfirmedOffset != session.Size {
		return Session{}, false, ErrIncomplete
	}
	row := tx.QueryRowContext(ctx, `
UPDATE capture_upload_session SET status='finalizing', updated_at=now(), completion_token=$3::uuid, completion_lease_until=clock_timestamp()+($4 * interval '1 millisecond')
WHERE tenant_id=$1 AND id=$2::uuid AND status IN ('uploading','finalizing')
RETURNING `+sessionColumns, tenantID, uploadID, uuid.NewString(), completionLeaseDuration.Milliseconds())
	updated, err := scanSession(row)
	if err != nil {
		return Session{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Session{}, false, err
	}
	return updated, true, nil
}

// 每页最多保留 16 MiB 的分块正文，兼顾数据库往返次数和并发完成请求的内存占用。
const chunkReadPageSize = 4

type storedChunk struct {
	offset  int64
	size    int
	payload []byte
}

// ReadChunks 只用于持有完成租约的上传。分块在完成期间不再追加，清理使尚未读完的请求校验失败。
func (s *PostgresStore) ReadChunks(ctx context.Context, tenantID, uploadID string, consume func([]byte) error) error {
	if !isCanonicalUploadID(uploadID) {
		return ErrNotFound
	}
	lastOffset, expectedOffset := int64(-1), int64(0)
	for {
		// 下一页按最后读到的偏移查询，不能按期望偏移跳过重叠分块。
		chunks, err := s.readChunkPage(ctx, tenantID, uploadID, lastOffset)
		if err != nil {
			return err
		}
		for _, chunk := range chunks {
			if chunk.offset != expectedOffset || chunk.size != len(chunk.payload) {
				return ErrIncomplete
			}
			if err := consume(chunk.payload); err != nil {
				return err
			}
			lastOffset = chunk.offset
			expectedOffset += int64(chunk.size)
		}
		if len(chunks) < chunkReadPageSize {
			break
		}
	}
	session, err := s.Get(ctx, tenantID, uploadID)
	if err != nil {
		return err
	}
	if expectedOffset != session.Size {
		return ErrIncomplete
	}
	return nil
}

func (s *PostgresStore) readChunkPage(ctx context.Context, tenantID, uploadID string, lastOffset int64) ([]storedChunk, error) {
	// 查询只沿现有主键取有限行数。异常超大分块只返回长度，交给连续性校验拒绝。
	rows, err := s.db.QueryContext(ctx, `
SELECT offset_bytes, size_bytes, CASE WHEN size_bytes <= $5 THEN payload END
FROM capture_upload_chunk
WHERE tenant_id=$1 AND capture_upload_session_id=$2::uuid AND offset_bytes>$3
ORDER BY offset_bytes ASC
LIMIT $4
`, tenantID, uploadID, lastOffset, chunkReadPageSize, DefaultChunkSize)
	if err != nil {
		return nil, err
	}
	// 返回前释放连接，后续消费可能因 MinIO 读取变慢而阻塞。
	defer rows.Close()
	chunks := make([]storedChunk, 0, chunkReadPageSize)
	for rows.Next() {
		var chunk storedChunk
		if err := rows.Scan(&chunk.offset, &chunk.size, &chunk.payload); err != nil {
			return nil, err
		}
		chunks = append(chunks, chunk)
	}
	return chunks, rows.Err()
}

func (s *PostgresStore) Complete(ctx context.Context, tenantID, uploadID, fileAssetID, captureFileID, completionToken string) (Session, error) {
	if !isCanonicalUploadID(uploadID) {
		return Session{}, ErrConflict
	}
	// 完成回执和分块清理同事务提交；失败回滚后仍可读取原分块重试。
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, err
	}
	defer func() { _ = tx.Rollback() }()
	row := tx.QueryRowContext(ctx, `
UPDATE capture_upload_session
SET status='completed', file_asset_id=$3::uuid, capture_file_id=$4::uuid,
    error_code=NULL, completed_at=now(), updated_at=now()
WHERE tenant_id=$1 AND id=$2::uuid AND status='finalizing' AND completion_token=$5::uuid
RETURNING `+sessionColumns, tenantID, uploadID, fileAssetID, captureFileID, completionToken)
	session, err := scanSession(row)
	if errors.Is(err, ErrNotFound) {
		return Session{}, ErrConflict
	}
	if err != nil {
		return Session{}, err
	}
	if session.Multipart.Key != "" {
		err = retireNativeParts(ctx, tx, tenantID, uploadID)
	} else {
		_, err = tx.ExecContext(ctx, `DELETE FROM capture_upload_chunk WHERE tenant_id=$1 AND capture_upload_session_id=$2::uuid`, tenantID, uploadID)
	}
	if err != nil {
		return Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return Session{}, err
	}
	return session, nil
}

func (s *PostgresStore) Resume(ctx context.Context, tenantID, uploadID, errorCode, completionToken string) error {
	return s.setFinalizingStatus(ctx, tenantID, uploadID, "uploading", errorCode, completionToken)
}

func (s *PostgresStore) Fail(ctx context.Context, tenantID, uploadID, errorCode, completionToken string) error {
	if !isCanonicalUploadID(uploadID) {
		return ErrConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, `
UPDATE capture_upload_session SET status='failed', error_code=NULLIF($3, ''), updated_at=now()
WHERE tenant_id=$1 AND id=$2::uuid AND status='finalizing' AND completion_token=$4::uuid
`, tenantID, uploadID, errorCode, completionToken)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrConflict
	}
	// 工作站保留来源资源。保留服务端失败分块只会留下不可信副本，无法帮助续传。
	if _, err := tx.ExecContext(ctx, `DELETE FROM capture_upload_chunk WHERE tenant_id=$1 AND capture_upload_session_id=$2::uuid`, tenantID, uploadID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) setFinalizingStatus(ctx context.Context, tenantID, uploadID, status, errorCode, completionToken string) error {
	if !isCanonicalUploadID(uploadID) {
		return ErrConflict
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE capture_upload_session SET status=$3, error_code=NULLIF($4, ''), updated_at=now()
WHERE tenant_id=$1 AND id=$2::uuid AND status='finalizing' AND completion_token=$5::uuid
`, tenantID, uploadID, status, errorCode, completionToken)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrConflict
	}
	return nil
}

// UUID 列直接比较才能使用会话和分块索引。入口只接受原文本查询能匹配的规范 ID。
func isCanonicalUploadID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

func getSessionForUpdate(ctx context.Context, tx *sql.Tx, tenantID, predicate string, args ...any) (Session, bool, error) {
	params := append([]any{tenantID}, args...)
	row := tx.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM capture_upload_session WHERE tenant_id=$1 AND `+predicate+` FOR UPDATE`, params...)
	session, err := scanSession(row)
	if errors.Is(err, ErrNotFound) {
		return Session{}, false, nil
	}
	return session, err == nil, err
}

func scanSession(scanner interface{ Scan(...any) error }) (Session, error) {
	var session Session
	var multipart []byte
	if err := scanner.Scan(
		&session.ID, &session.TenantID, &session.ExamID, &session.BatchID,
		&session.IdempotencyKey, &session.OriginalName, &session.ContentType, &session.SHA256, &session.Size,
		&session.ChunkSize, &session.ConfirmedOffset, &session.Status, &session.FileAssetID, &session.CaptureFileID,
		&session.ErrorCode, &session.CreatedAt, &session.CompletedAt, &session.CompletionToken, &session.CompletionLeaseUntil, &multipart,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Session{}, ErrNotFound
		}
		return Session{}, err
	}
	if len(multipart) > 0 {
		var ref [3]string
		if err := json.Unmarshal(multipart, &ref); err != nil {
			return Session{}, err
		}
		session.Multipart = files.MultipartUploadRef{Bucket: ref[0], Key: ref[1], ID: ref[2]}
	}
	return session, nil
}

func isUniqueViolation(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "unique constraint"))
}

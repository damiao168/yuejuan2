package exportjob

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const (
	expirationBatchSize     = 200
	expirationObjectTimeout = 5 * time.Second
)

// ExpirationStorage 提供清理所需的分页、对象时间与幂等删除。清理只使用配置的桶和导出前缀。
type ExpirationStorage interface {
	ListAfter(ctx context.Context, bucket, prefix, after string, limit int) ([]files.ObjectInfo, error)
	Stat(ctx context.Context, bucket, key string) (files.ObjectInfo, error)
	Remove(ctx context.Context, bucket, key string) error
}

type ExpirationSweep struct {
	store   *PostgresStore
	storage ExpirationStorage
	bucket  string
	mu      sync.Mutex
	after   string
}

func NewExpirationSweep(store *PostgresStore, storage ExpirationStorage, bucket string) (*ExpirationSweep, error) {
	if store == nil || storage == nil || len(bucket) > 63 || strings.TrimSpace(bucket) == "" {
		return nil, ErrInvalidInput
	}
	return &ExpirationSweep{store: store, storage: storage, bucket: bucket}, nil
}

// RunOnce 按对象键逐页扫描。跳过保留项和暂时失败项，下一轮从头重试，避免前面的键阻塞整桶清理。
func (s *ExpirationSweep) RunOnce(ctx context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	objects, err := s.storage.ListAfter(ctx, s.bucket, objectPrefix, s.after, expirationBatchSize)
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-retention)
	removed := 0
	var sweepErr error
	for _, object := range objects {
		if err := ctx.Err(); err != nil {
			return removed, errors.Join(sweepErr, err)
		}
		s.after = object.Key
		tenantID, exportID, fileID, valid := parseExportObjectKey(object.Key)
		if !valid || object.Bucket != s.bucket || !oldEnough(object, cutoff) {
			continue
		}
		objectContext, cancel := context.WithTimeout(ctx, expirationObjectTimeout)
		deleted, err := s.store.removeExpiredObject(objectContext, s.storage, object, cutoff, tenantID, exportID, fileID)
		cancel()
		if err != nil {
			sweepErr = errors.Join(sweepErr, err)
		}
		if deleted {
			removed++
		}
	}
	if len(objects) < expirationBatchSize {
		s.after = ""
	}
	return removed, sweepErr
}

func parseExportObjectKey(key string) (tenantID, exportID, fileID string, valid bool) {
	parts := strings.Split(key, "/")
	if len(parts) != 4 || parts[0]+"/" != objectPrefix {
		return "", "", "", false
	}
	fileID, extension, hasExtension := strings.Cut(parts[3], ".")
	if !hasExtension || (extension != "csv" && extension != "pdf" && extension != "xlsx") {
		return "", "", "", false
	}
	tenantID, exportID = parts[1], parts[2]
	return tenantID, exportID, fileID, validUUID(tenantID) && validUUID(exportID) && validUUID(fileID)
}

func oldEnough(object files.ObjectInfo, cutoff time.Time) bool {
	return !object.LastModified.IsZero() && !object.LastModified.After(cutoff)
}

func (s *PostgresStore) removeExpiredObject(ctx context.Context, storage ExpirationStorage, object files.ObjectInfo, cutoff time.Time, tenantID, exportID, fileID string) (bool, error) {
	ctx = db.WithTenant(ctx, tenantID)
	tx, err := s.database.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	allowed, err := canRemoveObject(ctx, tx, tenantID, exportID, fileID, object.Bucket)
	if err != nil || !allowed {
		return false, err
	}
	// 列表可能落后于对象恢复。持任务锁重新读取对象时间，避免删除刚写回的同名文件。
	current, err := storage.Stat(ctx, object.Bucket, object.Key)
	if errors.Is(err, files.ErrObjectNotFound) {
		return false, nil
	}
	if err != nil || !oldEnough(current, cutoff) {
		return false, err
	}
	if current.Bucket != object.Bucket || current.Key != object.Key {
		return false, ErrConflict
	}
	if err := storage.Remove(ctx, object.Bucket, object.Key); err != nil {
		return false, err
	}
	return true, nil
}

func canRemoveObject(ctx context.Context, tx *sql.Tx, tenantID, exportID, fileID, bucket string) (bool, error) {
	var status string
	var bound bool
	// 发布与续租都先锁任务。清理拿同一把锁并保留到删除结束，等待期间不能把提交中的产物误判为孤立对象。
	err := tx.QueryRowContext(ctx, `SELECT t.status, t.task_type='export' AND t.queue_name=`+jobTaskQueueSQL+` AND t.source_type=$3 AND t.source_id=j.id
FROM export_job j JOIN agent_worker_task t ON t.tenant_id=j.tenant_id AND t.id=j.task_id
WHERE j.tenant_id=$1::uuid AND j.id=$2::uuid FOR UPDATE OF t`, tenantID, exportID, sourceType).Scan(&status, &bound)
	if errors.Is(err, sql.ErrNoRows) {
		// 作业先提交再上传。已满 24 小时且没有作业的对象没有可恢复的发布事务。
		return true, nil
	}
	if err != nil || !bound {
		return false, err
	}
	switch status {
	case workerruntime.StatusSucceeded, workerruntime.StatusFailed, workerruntime.StatusDeadLetter, workerruntime.StatusCancelled:
	default:
		return false, nil
	}
	// 分开读产物，让等待任务锁之后的查询能看到发布事务提交的最新元数据。
	var recordedID, recordedBucket string
	var expired bool
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(file_id::text,''), COALESCE(storage_bucket,''), COALESCE(expires_at<=clock_timestamp(),false)
FROM export_job WHERE tenant_id=$1::uuid AND id=$2::uuid`, tenantID, exportID).Scan(&recordedID, &recordedBucket, &expired)
	if err != nil {
		return false, err
	}
	if recordedID == "" && status == workerruntime.StatusSucceeded {
		return false, ErrConflict
	}
	return recordedID != fileID || recordedBucket == bucket && expired, nil
}

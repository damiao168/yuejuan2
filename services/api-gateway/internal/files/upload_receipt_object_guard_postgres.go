package files

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// ErrUploadReceiptObjectBusy 表示对象暂时不能发布，结果事务需要回滚并保留原租约。
var ErrUploadReceiptObjectBusy = errors.New("upload receipt object is unavailable for commit")

// MapUploadReceiptObjectWriteError 把文件对象触发器的专属拒绝映射成可重试结果。
// 新资产在发布检查前插入，触发器先拒绝时也要回滚，避免把该冲突当成永久失败。
func MapUploadReceiptObjectWriteError(err error) error {
	var postgres *pgconn.PgError
	if errors.As(err, &postgres) && postgres.ConstraintName == "file_object_guard" &&
		(postgres.Code == "55P03" || postgres.Code == "23514") {
		return ErrUploadReceiptObjectBusy
	}
	return err
}

// GuardUploadReceiptObjects 核验即将发布的物理对象。固定查询的首个参数必须是当前租户。
func GuardUploadReceiptObjects(ctx context.Context, tx *sql.Tx, objectsQuery string, args ...any) error {
	var locked bool
	// 结果事务已持目标资产共享锁，删除方可能先持对象键再等资产行。对象集合来自固定 SQL，只尝试加锁，避免形成等待环。
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(bool_and(pg_try_advisory_xact_lock(
hashtextextended(storage_bucket||':'||storage_key,81701))),false)
FROM (`+objectsQuery+`) objects`, args...).Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return ErrUploadReceiptObjectBusy
	}
	// 删除可能刚刚提交。持键后重新读取同租户的对象别名，不能把已进入删除流程的物理对象发布给答卷。
	var unavailable bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM (`+objectsQuery+`) objects
 JOIN file_asset alias USING (storage_bucket,storage_key)
 WHERE alias.tenant_id=$1::uuid
   AND (alias.lifecycle_status IN ('pending_delete','delete_failed','deleted') OR alias.deleted_at IS NOT NULL)
)`, args...).Scan(&unavailable); err != nil {
		return err
	}
	if unavailable {
		return ErrUploadReceiptObjectBusy
	}
	return nil
}

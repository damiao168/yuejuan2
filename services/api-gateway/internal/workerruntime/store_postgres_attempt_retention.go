package workerruntime

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// MaxAttemptRetentionBatch 是每批允许扫描的旧尝试行数上限。
const MaxAttemptRetentionBatch = 2000

var errAttemptRetentionMaintenance = errors.New("worker attempt retention requires a scoped maintenance connection")

// AttemptRetentionCursor 保存上一个扫描批次的尾部，用作下一批的排他起点。
type AttemptRetentionCursor struct {
	completedAt pgtype.Timestamptz
	id          pgtype.UUID
}

// AttemptRetentionBatch 统计提交成功的一批。Next 为空时已到本轮末尾，下轮从头重扫。
type AttemptRetentionBatch struct {
	Scanned int
	Deleted int
	Next    *AttemptRetentionCursor
}

// AttemptRetentionPreview 统计当前批次中达到清理条件的行，包含其他事务锁住的候选。
type AttemptRetentionPreview struct {
	Scanned    int
	Candidates int
	Next       *AttemptRetentionCursor
}

// PreviewSupersededAttempts 使用启用 RLS 的维护池与 db.WithTenantMaintenance 读取一批候选。
// 每批使用独立的只读事务，无需获取尝试行锁。Next 为空表示扫描到了末尾。
func (s *PostgresStore) PreviewSupersededAttempts(ctx context.Context, after *AttemptRetentionCursor, batchSize int) (AttemptRetentionPreview, error) {
	page, err := s.attemptRetentionPage(ctx, previewSupersededAttemptsSQL, &sql.TxOptions{ReadOnly: true}, after, batchSize)
	return AttemptRetentionPreview{Scanned: page.scanned, Candidates: page.count, Next: page.next}, err
}

// PruneSupersededAttempts 只清理已经成功且保留期已满的任务中，成功前关闭的失败和过期尝试。
// 调用方使用启用 RLS 的维护池与 db.WithTenantMaintenance。失败时沿用原游标重试。
func (s *PostgresStore) PruneSupersededAttempts(ctx context.Context, after *AttemptRetentionCursor, batchSize int) (AttemptRetentionBatch, error) {
	page, err := s.attemptRetentionPage(ctx, pruneSupersededAttemptsSQL, nil, after, batchSize)
	return AttemptRetentionBatch{Scanned: page.scanned, Deleted: page.count, Next: page.next}, err
}

type attemptRetentionPage struct {
	scanned int
	count   int
	next    *AttemptRetentionCursor
}

func (s *PostgresStore) attemptRetentionPage(ctx context.Context, query string, txOptions *sql.TxOptions, after *AttemptRetentionCursor, batchSize int) (attemptRetentionPage, error) {
	if batchSize <= 0 {
		return attemptRetentionPage{}, ErrInvalidInput
	}
	limit := min(batchSize, MaxAttemptRetentionBatch)
	var cursor AttemptRetentionCursor
	if after != nil {
		cursor = *after
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, txOptions)
	if err != nil {
		return attemptRetentionPage{}, err
	}
	defer tx.Rollback()
	var page attemptRetentionPage
	var tail AttemptRetentionCursor
	var allowed bool
	if err := tx.QueryRowContext(ctx, query, cursor.completedAt, cursor.id, limit).
		Scan(&allowed, &page.scanned, &page.count, &tail.completedAt, &tail.id); err != nil {
		return attemptRetentionPage{}, err
	}
	if !allowed {
		return attemptRetentionPage{}, errAttemptRetentionMaintenance
	}
	// 按扫描尾部推进。即使满页里没有匹配项，后续页仍可能有候选。
	if page.scanned == limit {
		page.next = &tail
	}
	if err := tx.Commit(); err != nil {
		return attemptRetentionPage{}, err
	}
	return page, nil
}

// 两表均已启用强制 RLS。清理还要求维护标记和受限运行角色，普通租户不能据此删除本校尝试。
// 两个入口共用同一候选条件。预览读取匹配行，清理只处理本批能取得锁的匹配行。
const attemptRetentionCandidatesSQL = `
WITH maintenance AS MATERIALIZED (
  SELECT current_user = 'edugrade_tenant_runtime'
    AND current_setting('edugrade.tenant_id', true) IS NOT DISTINCT FROM 'maintenance' AS allowed
), scanned AS MATERIALIZED (
  SELECT a.completed_at, a.id, a.tenant_id, a.task_id
  FROM agent_worker_task_attempt AS a
  WHERE (SELECT allowed FROM maintenance)
    AND a.status IN ('failed', 'lease_expired')
    AND a.completed_at < statement_timestamp() - interval '720 hours'
    AND ($1::timestamptz IS NULL OR (a.completed_at, a.id) > ($1::timestamptz, $2::uuid))
  ORDER BY a.completed_at, a.id
  LIMIT LEAST($3::integer, 2000)
), tail AS (
  SELECT completed_at, id FROM scanned ORDER BY completed_at DESC, id DESC LIMIT 1
), eligible AS MATERIALIZED (
  SELECT a.tenant_id, a.task_id, a.id
  FROM scanned AS page
  JOIN agent_worker_task_attempt AS a USING (tenant_id, task_id, id)
  JOIN agent_worker_task AS t ON t.tenant_id = a.tenant_id AND t.id = a.task_id
  WHERE t.status = 'succeeded'
    AND t.completed_at < statement_timestamp() - interval '720 hours'
    AND (t.lease_expires_at IS NULL OR t.lease_expires_at < statement_timestamp())
    AND a.attempt_no < t.attempt_count
    AND a.status IN ('failed', 'lease_expired')
    AND a.completed_at < statement_timestamp() - interval '720 hours'
    AND EXISTS (
      SELECT 1
      FROM agent_worker_task_attempt AS final_attempt
      WHERE final_attempt.tenant_id = t.tenant_id AND final_attempt.task_id = t.id
        AND final_attempt.attempt_no = t.attempt_count AND final_attempt.status = 'succeeded'
        AND a.completed_at <= final_attempt.completed_at AND final_attempt.completed_at <= t.completed_at
    )
`

const previewSupersededAttemptsSQL = attemptRetentionCandidatesSQL + `
)
SELECT (SELECT allowed FROM maintenance), (SELECT count(*) FROM scanned), (SELECT count(*) FROM eligible),
       (SELECT completed_at FROM tail), (SELECT id FROM tail)`

// 只锁尝试行。更新成功任务会改变回执依赖的 xmin，且和完成回放竞争父任务锁。
const pruneSupersededAttemptsSQL = attemptRetentionCandidatesSQL + `
  FOR UPDATE OF a SKIP LOCKED
), removed AS (
  DELETE FROM agent_worker_task_attempt AS a
  USING eligible AS e
  WHERE a.tenant_id = e.tenant_id AND a.task_id = e.task_id AND a.id = e.id
  RETURNING a.id
)
SELECT (SELECT allowed FROM maintenance), (SELECT count(*) FROM scanned), (SELECT count(*) FROM removed),
       (SELECT completed_at FROM tail), (SELECT id FROM tail)`

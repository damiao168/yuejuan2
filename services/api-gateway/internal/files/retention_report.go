package files

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

type RetentionCandidate struct {
	AssetID        string    `json:"asset_id"`
	OwnerType      string    `json:"owner_type"`
	RetentionUntil time.Time `json:"retention_until"`
}

type RetentionReportPage struct {
	Candidates  []RetentionCandidate `json:"candidates"`
	NextAfterID string               `json:"next_after_id,omitempty"`
}

// ReportExpiredRetention 按指定租户分页列出本次查询时符合条件的资产。
// 由维护命令提供跨租户维护上下文，以便排除其他租户持有的对象别名。结果不授权清理。
func (s *PostgresStore) ReportExpiredRetention(ctx context.Context, tenantID, afterID string, limit int) (RetentionReportPage, error) {
	tenant, err := uuid.Parse(tenantID)
	if err != nil || tenant == uuid.Nil {
		return RetentionReportPage{}, errors.New("retention report requires a tenant UUID")
	}
	if afterID != "" {
		cursor, err := uuid.Parse(afterID)
		if err != nil {
			return RetentionReportPage{}, errors.New("retention report cursor must be an asset UUID")
		}
		afterID = cursor.String()
	}
	if limit < 1 || limit > 1000 {
		return RetentionReportPage{}, errors.New("retention report limit must be between 1 and 1000")
	}

	// 引用检查函数会执行独立查询。用只读的可重复读事务，使这些查询也使用该页的数据库快照。
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return RetentionReportPage{}, err
	}
	defer tx.Rollback()

	// 租户作用域看不到其它租户的对象别名；启用 RLS 的连接须使用维护作用域。
	var canSeeAliases bool
	if err := tx.QueryRowContext(ctx, `
SELECT NOT row_security_active('file_asset'::regclass)
    OR COALESCE(current_setting('edugrade.tenant_id', true) = 'maintenance', false)`).Scan(&canSeeAliases); err != nil {
		return RetentionReportPage{}, err
	}
	if !canSeeAliases {
		return RetentionReportPage{}, errors.New("retention report requires the database maintenance scope")
	}

	// 空期限表示未配置策略。
	// 采集原件即使没有直接引用，也可能用于复核已有成绩或发布版本，先留给业务核验。
	rows, err := tx.QueryContext(ctx, `
SELECT asset.id::text, asset.owner_type, asset.retention_until
FROM file_asset asset
WHERE asset.tenant_id=$1 AND ($2='' OR asset.id>NULLIF($2,'')::uuid)
  AND asset.deleted_at IS NULL AND asset.lifecycle_status='active'
  AND isfinite(asset.retention_until) AND asset.retention_until<=statement_timestamp() AND NOT asset.legal_hold
  AND asset.storage_key LIKE 'tenant/' || asset.tenant_id::text || '/%'
  AND asset.submission_id IS NULL
  AND ((asset.owner_type='generic' AND asset.exam_id IS NULL AND asset.owner_id IS NULL)
    OR (asset.owner_type='capture_batch' AND asset.exam_id IS NOT NULL AND asset.owner_id IS NOT NULL))
  AND NOT EXISTS (
    SELECT 1 FROM file_asset alias
    WHERE alias.storage_bucket=asset.storage_bucket AND alias.storage_key=asset.storage_key AND alias.id<>asset.id
  )
  AND NOT EXISTS (
    SELECT 1 FROM score_release release
    WHERE release.tenant_id=asset.tenant_id AND release.exam_id=asset.exam_id
      AND (release.status<>'discarded' OR release.published_at IS NOT NULL)
  )
  AND NOT EXISTS (
    SELECT 1 FROM final_grade grade
    WHERE grade.tenant_id=asset.tenant_id AND grade.exam_id=asset.exam_id AND grade.deleted_at IS NULL
  )
  AND NOT EXISTS (
    SELECT 1 FROM submission_grade grade
    WHERE grade.tenant_id=asset.tenant_id AND grade.exam_id=asset.exam_id AND grade.deleted_at IS NULL
  )
  AND NOT EXISTS (
    SELECT 1 FROM question_grade grade
    WHERE grade.tenant_id=asset.tenant_id AND grade.exam_id=asset.exam_id AND grade.deleted_at IS NULL
  )
  AND NOT edugrade_file_asset_referenced(asset.tenant_id,asset.id)
ORDER BY asset.id
LIMIT $3`, tenant, afterID, limit+1)
	if err != nil {
		return RetentionReportPage{}, err
	}
	defer rows.Close()
	page := RetentionReportPage{Candidates: make([]RetentionCandidate, 0, limit)}
	for rows.Next() {
		var candidate RetentionCandidate
		if err := rows.Scan(&candidate.AssetID, &candidate.OwnerType, &candidate.RetentionUntil); err != nil {
			return RetentionReportPage{}, err
		}
		if len(page.Candidates) == limit {
			page.NextAfterID = page.Candidates[limit-1].AssetID
			continue
		}
		page.Candidates = append(page.Candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		return RetentionReportPage{}, err
	}
	if err := tx.Commit(); err != nil {
		return RetentionReportPage{}, err
	}
	return page, nil
}

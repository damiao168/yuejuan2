package dashboard

import (
	"context"
	"database/sql"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
)

// ActivityStore 是运维投影，不是合规审计读取器；实现必须在每次查询中强制应用服务端派生的作用域。
type ActivityStore interface {
	ListRecent(ctx context.Context, tenantID string, scope auth.AccessScope, limit int) ([]RecentActivity, error)
}

type PostgresActivityStore struct{ db *sql.DB }

func NewPostgresActivityStore(db *sql.DB) *PostgresActivityStore {
	return &PostgresActivityStore{db: db}
}

func (s *PostgresActivityStore) ListRecent(ctx context.Context, tenantID string, scope auth.AccessScope, limit int) ([]RecentActivity, error) {
	if s == nil || s.db == nil {
		return nil, sql.ErrConnDone
	}
	if limit <= 0 || limit > 20 {
		limit = 5
	}
	// 只把规范的服务端范围 ID 传给 uuid[]，避免改用原生比较后扩大可见范围。
	mode := scope.QueryMode()
	rows, err := s.db.QueryContext(ctx, `
SELECT id::text,event_type,target_type,COALESCE(target_id::text,''),title,summary,severity,happened_at,action_path
FROM activity_event
WHERE tenant_id=$1::uuid
  AND ($2 IN ('platform','tenant')
    OR ($2='school' AND school_id=ANY($3::uuid[]))
    OR ($2='class' AND exam_id=ANY($4::uuid[])))
ORDER BY happened_at DESC,id DESC
LIMIT $5
`, tenantID, mode, db.CanonicalUUIDFilters(scope.SchoolIDs), db.CanonicalUUIDFilters(scope.ExamIDs), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]RecentActivity, 0, limit)
	for rows.Next() {
		var item RecentActivity
		if err := rows.Scan(&item.ID, &item.Action, &item.TargetType, &item.TargetID, &item.Title, &item.Summary, &item.Severity, &item.CreatedAt, &item.DrilldownPath); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

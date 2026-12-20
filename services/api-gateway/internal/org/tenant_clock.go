package org

import (
	"context"
	"time"
)

// DefaultTenantTimezone 与租户日历迁移中的默认时区一致，供没有持久化租户配置的内存存储使用。
const DefaultTenantTimezone = "Asia/Shanghai"

const activeTenantClockScope = `
FROM tenant
WHERE id = $1::uuid AND status = 'active' AND deleted_at IS NULL`

// TenantTimezone 读取已认证租户的日历时区。应用该时区换算业务日期时，必须保留各时点自己的偏移。
func (s *PostgresStore) TenantTimezone(ctx context.Context, tenantID string) (string, error) {
	var timezone string
	err := s.db.QueryRowContext(ctx, `SELECT timezone`+activeTenantClockScope, tenantID).Scan(&timezone)
	return timezone, err
}

// TenantLocalTime 通过与学校日历相同的 PostgreSQL 时区数据换算已认证租户的当地时间。
// 使用给定时点计算偏移，可区分夏令时回拨时重复的当地时间。结果的固定偏移只适用于该时点。
func (s *PostgresStore) TenantLocalTime(ctx context.Context, tenantID string, instant time.Time) (time.Time, error) {
	var timezone string
	var offsetSeconds int
	err := s.db.QueryRowContext(ctx, `
SELECT timezone, EXTRACT(EPOCH FROM
  (($2::timestamptz AT TIME ZONE timezone) - ($2::timestamptz AT TIME ZONE 'UTC')))::integer`+
		activeTenantClockScope, tenantID, instant).Scan(&timezone, &offsetSeconds)
	if err != nil {
		return time.Time{}, err
	}
	return instant.In(time.FixedZone(timezone, offsetSeconds)), nil
}

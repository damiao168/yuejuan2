package org

import (
	"context"
	"database/sql"
	"time"
)

// 读学校和写年级使用同一组学年输入。存量的当前学年标记优先，只有未标记时才按租户日历推算。
// 先按租户时区取民用日期，避免数据库会话时区、应用主机时钟与浏览器时区各自决定跨年边界。
const schoolCalendarFields = `t.academic_year_start_month, current_year.start_year,
  (statement_timestamp() AT TIME ZONE t.timezone)::date`

const schoolCalendarJoins = `
  JOIN tenant t ON t.id = school.tenant_id
  LEFT JOIN academic_year current_year ON current_year.tenant_id = school.tenant_id
    AND current_year.school_id = school.id AND current_year.is_current AND current_year.deleted_at IS NULL`

type schoolCalendar struct {
	startMonth     int
	configuredYear sql.NullInt32
	localDate      time.Time
}

func (c schoolCalendar) startYear() int {
	if c.configuredYear.Valid {
		return int(c.configuredYear.Int32)
	}
	return schoolYearStart(c.localDate, time.Month(c.startMonth))
}

func schoolYearStart(localDate time.Time, startMonth time.Month) int {
	year := localDate.Year()
	if localDate.Month() < startMonth {
		year--
	}
	return year
}

// 年级写入先锁定学校，再读取日历，以免等待锁期间浏览器看到的旧学年继续用于校验。
func readSchoolCalendar(ctx context.Context, tx *sql.Tx, tenantID, schoolID string) (schoolCalendar, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+schoolCalendarFields+` FROM school`+schoolCalendarJoins+`
WHERE school.tenant_id=$1 AND school.id=$2::uuid AND school.deleted_at IS NULL`, tenantID, schoolID)
	var calendar schoolCalendar
	err := row.Scan(&calendar.startMonth, &calendar.configuredYear, &calendar.localDate)
	return calendar, err
}

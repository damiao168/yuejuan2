-- 存量租户沿用上海时区和九月开学。已有学校的当前学年标记及历史日期保留原值。
-- 月份限定为公历月份。时区使用 PostgreSQL 可识别的 IANA 名称，避免运行时读取失败。
ALTER TABLE tenant
  ADD COLUMN timezone TEXT NOT NULL DEFAULT 'Asia/Shanghai',
  ADD COLUMN academic_year_start_month SMALLINT NOT NULL DEFAULT 9,
  ADD CONSTRAINT chk_tenant_timezone CHECK (
    (timezone = 'UTC' OR timezone ~ '^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)+$')
    AND pg_catalog.timezone(timezone, TIMESTAMPTZ '2000-01-01 00:00:00+00') IS NOT NULL
  ),
  ADD CONSTRAINT chk_tenant_academic_year_start_month CHECK (academic_year_start_month BETWEEN 1 AND 12);

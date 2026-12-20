package org

import (
	"context"
	"database/sql"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
)

// 开户前在平台请求的原有范围内取一次模板。三类数据来自同一语句快照，
// 只传业务编码和说明，不把平台主键、账号绑定或平台专用角色复制到学校。
func (s *PostgresStore) tenantGrantTemplate(ctx context.Context) (string, error) {
	if tenant, bound := db.TenantFromContext(ctx); bound && tenant != auth.PlatformTenantID {
		return "", auth.ErrForbidden
	}
	var template string
	err := s.db.QueryRowContext(ctx, `
WITH roles AS (
  SELECT id, code, name, scope_type, description FROM role
  WHERE tenant_id=$1 AND deleted_at IS NULL
    AND code IN ('tenant_admin', 'school_admin', 'teacher', 'grader', 'auditor', 'arbitrator', 'student',
                 'page_processing_worker', 'ocr_worker', 'image_quality_worker')
), permissions AS (
  SELECT id, code, name, resource, action, description FROM permission
  WHERE tenant_id=$1 AND deleted_at IS NULL
), assignments AS (
  SELECT r.code AS role_code, p.code AS permission_code
  FROM role_permission rp
  JOIN roles r ON r.id=rp.role_id
  JOIN permissions p ON p.id=rp.permission_id
  WHERE rp.tenant_id=$1 AND rp.deleted_at IS NULL
)
SELECT jsonb_build_object(
  'roles', (SELECT jsonb_agg(to_jsonb(r) - 'id') FROM roles r),
  'permissions', (SELECT jsonb_agg(to_jsonb(p) - 'id') FROM permissions p),
  'assignments', (SELECT jsonb_agg(a) FROM assignments a)
)::text
WHERE EXISTS (SELECT FROM assignments WHERE role_code='school_admin')`, auth.PlatformTenantID).Scan(&template)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("school administrator grant template unavailable")
	}
	return template, err
}

// 新租户事务不切换连接范围。直接用本次写入返回的主键建立映射，
// 任一映射缺失都让整次开户回滚，不能留下能登录却没有权限的首位管理员。
func applyTenantGrantTemplate(ctx context.Context, tx *sql.Tx, tenantID, template string) error {
	var complete bool
	err := tx.QueryRowContext(ctx, `
WITH roles AS (
  INSERT INTO role (tenant_id, code, name, scope_type, description)
  SELECT $1, code, name, scope_type, description
  FROM jsonb_to_recordset($2::jsonb->'roles') AS r(code text, name text, scope_type text, description text)
  RETURNING id, code
), permissions AS (
  INSERT INTO permission (tenant_id, code, name, resource, action, description)
  SELECT $1, code, name, resource, action, description
  FROM jsonb_to_recordset($2::jsonb->'permissions') AS p(code text, name text, resource text, action text, description text)
  RETURNING id, code
), assignments AS (
  INSERT INTO role_permission (tenant_id, role_id, permission_id)
  SELECT $1, r.id, p.id
  FROM jsonb_to_recordset($2::jsonb->'assignments') AS a(role_code text, permission_code text)
  JOIN roles r ON r.code=a.role_code
  JOIN permissions p ON p.code=a.permission_code
  RETURNING 1
)
SELECT (SELECT count(*) FROM roles)=jsonb_array_length($2::jsonb->'roles')
   AND (SELECT count(*) FROM permissions)=jsonb_array_length($2::jsonb->'permissions')
   AND (SELECT count(*) FROM assignments)=jsonb_array_length($2::jsonb->'assignments')`, tenantID, template).Scan(&complete)
	if err != nil {
		return err
	}
	if !complete {
		return errors.New("incomplete school grant template")
	}
	return nil
}

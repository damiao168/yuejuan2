-- 处理角色只保留内部执行权限。上传和下载由活动任务约束，不再授予文件或 OCR 管理权限。
INSERT INTO permission (tenant_id, code, name, resource, action, description)
SELECT id, 'worker:execute', 'Execute worker tasks', 'worker', 'execute', '领取和执行本角色的后台任务'
FROM tenant WHERE deleted_at IS NULL
ON CONFLICT (tenant_id, code) DO NOTHING;

INSERT INTO role (tenant_id, code, name, scope_type, description)
SELECT t.id, worker.code, worker.name, 'service', worker.description
FROM tenant t
CROSS JOIN (VALUES
  ('ocr_worker', 'OCR Worker', 'OCR、公式识别与数学理解后台工作账号'),
  ('image_quality_worker', 'Image Quality Worker', '图像质量后台工作账号')
) AS worker(code, name, description)
WHERE t.deleted_at IS NULL
ON CONFLICT (tenant_id, code) DO NOTHING;

UPDATE role_permission rp
SET deleted_at = now(), updated_at = now()
FROM role r, permission p
WHERE rp.tenant_id = r.tenant_id AND rp.role_id = r.id
  AND p.tenant_id = rp.tenant_id AND p.id = rp.permission_id
  AND r.code IN ('page_processing_worker', 'ocr_worker', 'image_quality_worker')
  AND p.code <> 'worker:execute' AND rp.deleted_at IS NULL;

INSERT INTO role_permission (tenant_id, role_id, permission_id)
SELECT r.tenant_id, r.id, p.id
FROM role r JOIN permission p ON p.tenant_id = r.tenant_id
WHERE r.code IN ('page_processing_worker', 'ocr_worker', 'image_quality_worker')
  AND r.scope_type = 'service' AND r.deleted_at IS NULL
  AND p.code = 'worker:execute' AND p.deleted_at IS NULL
ON CONFLICT (tenant_id, role_id, permission_id) DO UPDATE SET deleted_at = NULL, updated_at = now();

-- 仅回填平台租户中使用默认用户名且原先只有页面处理服务角色的账号。
-- 自定义用户名没有可信的职责映射，仍限页面处理，须按部署配置人工核对。
WITH eligible AS MATERIALIZED (
  SELECT u.tenant_id, u.id AS user_id, ur.id AS legacy_assignment_id, target.id AS target_role_id
  FROM app_user u
  JOIN user_role ur ON ur.tenant_id = u.tenant_id AND ur.user_id = u.id AND ur.deleted_at IS NULL
  JOIN role legacy ON legacy.tenant_id = ur.tenant_id AND legacy.id = ur.role_id
  JOIN role target ON target.tenant_id = u.tenant_id AND target.code = u.username
  WHERE u.tenant_id = '00000000-0000-0000-0000-000000000001'::uuid
    AND u.username IN ('ocr_worker', 'image_quality_worker')
    AND u.status = 'active' AND u.deleted_at IS NULL AND u.school_id IS NULL
    AND legacy.code = 'page_processing_worker' AND legacy.deleted_at IS NULL
    AND legacy.scope_type = 'service' AND ur.data_scope = '{"scope":"service"}'::jsonb
    AND target.scope_type = 'service' AND target.deleted_at IS NULL
    AND NOT EXISTS (
      SELECT FROM user_role other
      WHERE other.tenant_id = u.tenant_id AND other.user_id = u.id
        AND other.id <> ur.id AND other.deleted_at IS NULL
    )
), assigned AS (
  INSERT INTO user_role (tenant_id, user_id, role_id, data_scope)
  SELECT tenant_id, user_id, target_role_id, '{"scope":"service"}'::jsonb FROM eligible
  ON CONFLICT (tenant_id, user_id, role_id) DO UPDATE
    SET data_scope = EXCLUDED.data_scope, deleted_at = NULL, updated_at = now()
  RETURNING tenant_id, user_id
), retired AS (
  UPDATE user_role ur SET deleted_at = now(), updated_at = now()
  FROM eligible e JOIN assigned a USING (tenant_id, user_id)
  WHERE ur.id = e.legacy_assignment_id
  RETURNING ur.tenant_id, ur.user_id
)
-- 角色切换与令旧会话失效在同一事务提交，Worker 下次请求需重新登录。
UPDATE app_user u SET security_epoch = security_epoch + 1, updated_at = now()
FROM retired r WHERE u.tenant_id = r.tenant_id AND u.id = r.user_id;

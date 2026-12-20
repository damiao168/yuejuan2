-- tenant:manage 仅用于平台跨租户操作。学校和租户管理员原有的组织、阅卷和证据权限仍独立授权。
UPDATE role_permission rp
SET deleted_at = now(), updated_at = now()
FROM role r, permission p
WHERE rp.tenant_id = r.tenant_id AND rp.role_id = r.id
  AND p.tenant_id = rp.tenant_id AND p.id = rp.permission_id
  AND r.code IN ('tenant_admin', 'school_admin')
  AND p.code = 'tenant:manage' AND rp.deleted_at IS NULL;

-- 开户时先由已授权的平台请求读取模板，再在新租户事务中按编码复制。
-- 登录尚未绑定租户，沿用 000316 的只读范围。旧版网关不能再直接联查权限表，需同步升级。
ALTER TABLE public.role ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.role FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.role FOR ALL TO edugrade_tenant_runtime
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));
CREATE POLICY role_session_lookup ON public.role FOR SELECT TO pg_database_owner
  USING (current_user = 'pg_database_owner' AND deleted_at IS NULL
         AND (current_setting('edugrade.tenant_id', true) IN ('unscoped', tenant_id::text)
              OR (coalesce(current_setting('edugrade.tenant_id', true), '') = ''
                  AND pg_has_role(session_user, 'pg_database_owner', 'MEMBER'))));

ALTER TABLE public.permission ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.permission FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.permission FOR ALL TO edugrade_tenant_runtime
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));
CREATE POLICY permission_session_lookup ON public.permission FOR SELECT TO pg_database_owner
  USING (current_user = 'pg_database_owner' AND deleted_at IS NULL
         AND (current_setting('edugrade.tenant_id', true) IN ('unscoped', tenant_id::text)
              OR (coalesce(current_setting('edugrade.tenant_id', true), '') = ''
                  AND pg_has_role(session_user, 'pg_database_owner', 'MEMBER'))));

ALTER TABLE public.role_permission ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.role_permission FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.role_permission FOR ALL TO edugrade_tenant_runtime
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));
CREATE POLICY role_permission_session_lookup ON public.role_permission FOR SELECT TO pg_database_owner
  USING (current_user = 'pg_database_owner' AND deleted_at IS NULL
         AND (current_setting('edugrade.tenant_id', true) IN ('unscoped', tenant_id::text)
              OR (coalesce(current_setting('edugrade.tenant_id', true), '') = ''
                  AND pg_has_role(session_user, 'pg_database_owner', 'MEMBER'))));

-- 角色和用户绑定的列授权已在 000316 限定。会话查询不需要权限说明、操作人或写入权限。
GRANT SELECT (tenant_id, role_id, permission_id, deleted_at) ON public.role_permission TO pg_database_owner;
GRANT SELECT (id, tenant_id, code, deleted_at) ON public.permission TO pg_database_owner;

-- 只接受会话凭据，不接受外部指定的用户或租户。先确认身份再聚合：
-- 无效凭据不返回行，有效但已无角色的用户返回空授权，不能沿用缓存中的旧权限。
CREATE FUNCTION public.auth_session_grants(p_hash text, p_now timestamptz, p_allow_locked boolean)
RETURNS TABLE (roles text[], permissions text[], data_scope jsonb)
LANGUAGE sql STABLE STRICT SECURITY DEFINER ROWS 1
SET search_path = pg_catalog, pg_temp
AS $$
  SELECT grants.roles, grants.permissions, grants.data_scope
  FROM public.auth_session_identity(p_hash, p_now, p_allow_locked) u
  CROSS JOIN LATERAL (
    WITH active_roles AS (
      SELECT r.id, r.code, ur.data_scope
      FROM public.user_role ur
      JOIN public.role r ON r.tenant_id = ur.tenant_id AND r.id = ur.role_id AND r.deleted_at IS NULL
      WHERE ur.tenant_id = u.tenant_id AND ur.user_id = u.id AND ur.deleted_at IS NULL
    )
    SELECT COALESCE(array_agg(ar.code ORDER BY ar.code), '{}') AS roles,
           (SELECT COALESCE(array_agg(DISTINCT p.code ORDER BY p.code), '{}')
            FROM active_roles permitted
            JOIN public.role_permission rp ON rp.tenant_id = u.tenant_id AND rp.role_id = permitted.id
              AND rp.deleted_at IS NULL
            JOIN public.permission p ON p.tenant_id = rp.tenant_id AND p.id = rp.permission_id
              AND p.deleted_at IS NULL) AS permissions,
           COALESCE(jsonb_object_agg(ar.code, ar.data_scope), '{}') AS data_scope
    FROM active_roles ar
  ) grants
$$;
ALTER FUNCTION public.auth_session_grants(text,timestamptz,boolean) OWNER TO pg_database_owner;
REVOKE ALL ON FUNCTION public.auth_session_grants(text,timestamptz,boolean) FROM PUBLIC, edugrade_tenant_runtime;
GRANT EXECUTE ON FUNCTION public.auth_session_grants(text,timestamptz,boolean) TO edugrade_tenant_runtime;

-- 新入口已包含原有角色查询，不再对运行角色提供中间的角色 ID。
DROP FUNCTION public.auth_session_user_roles(text,timestamptz,boolean);

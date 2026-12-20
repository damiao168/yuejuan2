-- 保留既有绑定、授权变更日志及审计触发器。旧网关在绑定租户前直查会得到空角色，需配套升级。
-- 平台开户在新租户内写首个管理员，跨租户引导和本地 Worker 配置使用显式维护连接。
ALTER TABLE public.user_role ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.user_role FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.user_role FOR ALL TO edugrade_tenant_runtime
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

-- 只有下方函数的所有者能按登录规则读取有效绑定。运行角色仍需绑定租户才能直接访问表。
-- 与 000315 一致，缺少设置只兼容未启用连接器的本地数据库所有者，维护连接不能代用户登录。
GRANT SELECT (tenant_id, user_id, role_id, deleted_at, data_scope) ON public.user_role TO pg_database_owner;
GRANT SELECT (id, tenant_id, code, deleted_at) ON public.role TO pg_database_owner;
CREATE POLICY user_role_session_lookup ON public.user_role FOR SELECT TO pg_database_owner
  USING (current_user = 'pg_database_owner' AND deleted_at IS NULL
         AND (current_setting('edugrade.tenant_id', true) IN ('unscoped', tenant_id::text)
              OR (coalesce(current_setting('edugrade.tenant_id', true), '') = ''
                  AND pg_has_role(session_user, 'pg_database_owner', 'MEMBER'))));

-- 函数可由运行角色单独调用，必须再次凭哈希验证主体，不能接受调用方指定的租户或账号。
-- 000315 同时核对请求时间和数据库时间。只返回该账号仍有效的角色，权限仍由网关在同一语句中聚合。
CREATE FUNCTION public.auth_session_user_roles(p_hash text, p_now timestamptz, p_allow_locked boolean)
RETURNS TABLE (role_id uuid, role_code text, data_scope jsonb)
LANGUAGE sql STABLE STRICT SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
  SELECT r.id, r.code, ur.data_scope
  FROM public.auth_session_identity(p_hash, p_now, p_allow_locked) u
  JOIN public.user_role ur ON ur.tenant_id = u.tenant_id AND ur.user_id = u.id AND ur.deleted_at IS NULL
  JOIN public.role r ON r.tenant_id = ur.tenant_id AND r.id = ur.role_id AND r.deleted_at IS NULL
$$;
ALTER FUNCTION public.auth_session_user_roles(text,timestamptz,boolean) OWNER TO pg_database_owner;
REVOKE ALL ON FUNCTION public.auth_session_user_roles(text,timestamptz,boolean) FROM PUBLIC, edugrade_tenant_runtime;
GRANT EXECUTE ON FUNCTION public.auth_session_user_roles(text,timestamptz,boolean) TO edugrade_tenant_runtime;

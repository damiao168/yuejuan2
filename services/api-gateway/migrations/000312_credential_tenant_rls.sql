-- 登录前尚未绑定租户。运行角色只能凭完整的有效哈希取得一个租户编号，
-- 不能借此读取账号、口令或其他链接。预览和消费仍要在该租户重新校验状态，消费时加锁。
-- 000143 的唯一键保证每种用途的哈希最多匹配一行，激活和恢复各自查询各自的表。
ALTER TABLE public.auth_activation ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.auth_activation FORCE ROW LEVEL SECURITY;
ALTER TABLE public.auth_recovery ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.auth_recovery FORCE ROW LEVEL SECURITY;

CREATE POLICY edugrade_tenant_isolation ON public.auth_activation FOR ALL TO edugrade_tenant_runtime
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));
CREATE POLICY edugrade_tenant_isolation ON public.auth_recovery FOR ALL TO edugrade_tenant_runtime
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

-- 沿用授权缓存的内置数据库所有者，网关登录没有该角色。函数只读指定列，
-- 固定搜索路径和表名，不能通过临时对象或换表参数读到另一类凭据。
GRANT SELECT (tenant_id, token_hash, used_at, expires_at)
  ON public.auth_activation, public.auth_recovery TO pg_database_owner;
CREATE POLICY activation_login_lookup ON public.auth_activation FOR SELECT TO pg_database_owner
  USING (current_user = 'pg_database_owner' AND used_at IS NULL AND expires_at > statement_timestamp());
CREATE POLICY recovery_login_lookup ON public.auth_recovery FOR SELECT TO pg_database_owner
  USING (current_user = 'pg_database_owner' AND used_at IS NULL AND expires_at > statement_timestamp());

CREATE FUNCTION public.auth_activation_tenant(p_hash text)
RETURNS TABLE (tenant_id uuid)
LANGUAGE sql STABLE STRICT SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
  SELECT token.tenant_id FROM public.auth_activation AS token
  WHERE token.token_hash = p_hash AND token.used_at IS NULL AND token.expires_at > statement_timestamp()
    AND coalesce(nullif(current_setting('edugrade.tenant_id', true), ''), 'unscoped')
        IN ('unscoped', token.tenant_id::text)
$$;
ALTER FUNCTION public.auth_activation_tenant(text) OWNER TO pg_database_owner;
REVOKE ALL ON FUNCTION public.auth_activation_tenant(text) FROM PUBLIC, edugrade_tenant_runtime;
GRANT EXECUTE ON FUNCTION public.auth_activation_tenant(text) TO edugrade_tenant_runtime;

CREATE FUNCTION public.auth_recovery_tenant(p_hash text)
RETURNS TABLE (tenant_id uuid)
LANGUAGE sql STABLE STRICT SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
  SELECT token.tenant_id FROM public.auth_recovery AS token
  WHERE token.token_hash = p_hash AND token.used_at IS NULL AND token.expires_at > statement_timestamp()
    AND coalesce(nullif(current_setting('edugrade.tenant_id', true), ''), 'unscoped')
        IN ('unscoped', token.tenant_id::text)
$$;
ALTER FUNCTION public.auth_recovery_tenant(text) OWNER TO pg_database_owner;
REVOKE ALL ON FUNCTION public.auth_recovery_tenant(text) FROM PUBLIC, edugrade_tenant_runtime;
GRANT EXECUTE ON FUNCTION public.auth_recovery_tenant(text) TO edugrade_tenant_runtime;

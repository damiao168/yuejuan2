-- 保留现有会话和安全版本。网关需配套升级，旧版匿名直查不会再看见任何会话。
-- 已认证的请求只能在本租户处理设备。后台汇总与审计触发器已按受影响的租户绑定作用域。
ALTER TABLE public.auth_session ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.auth_session FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.auth_session FOR ALL TO edugrade_tenant_runtime
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

-- 000261 已授予核对缓存所需的主体验证列，000313 已授予校验租户和账号状态所需的列。
-- 这里仅补充会话鉴权所读的字段。函数所有者不需要读取密码、设备指纹或写会话。
GRANT SELECT (security_epoch, locked_at, session_type, auth_level, reauthenticated_at,
              risk_level, risk_action, risk_policy_version, last_seen_at)
  ON public.auth_session TO pg_database_owner;
GRANT SELECT (username, display_name, must_change_password, security_epoch)
  ON public.app_user TO pg_database_owner;

-- 两个只读入口共用此策略。维护连接不代用户登录，已有租户也不能用另一租户的凭据切换身份。
-- 未启用连接器的本地数据库所有者才可以缺少设置，正式匿名连接必须显式处于 unscoped。
CREATE POLICY auth_session_login_lookup ON public.auth_session FOR SELECT TO pg_database_owner
  USING (current_user = 'pg_database_owner'
         AND revoked_at IS NULL AND expires_at > statement_timestamp()
         AND token_hash COLLATE "C" ~ '^[0-9a-f]{64}$'
         AND (current_setting('edugrade.tenant_id', true) IN ('unscoped', tenant_id::text)
              OR (coalesce(current_setting('edugrade.tenant_id', true), '') = ''
                  AND pg_has_role(session_user, 'pg_database_owner', 'MEMBER'))));

-- 000001 的哈希唯一键最多定位一个会话。只返回构造身份与判断是否刷新活跃时间所需的字段。
-- 数据库时钟防止用旧请求时间复活已过期凭据。重新认证和退出只放宽锁屏条件。
CREATE FUNCTION public.auth_session_identity(p_hash text, p_now timestamptz, p_allow_locked boolean)
RETURNS TABLE (id uuid, tenant_id uuid, code text, username text, display_name text, status text,
               must_change_password boolean, session_type text, auth_level smallint, reauthenticated_at timestamptz,
               risk_level text, risk_action text, risk_policy_version text, last_seen_at timestamptz)
LANGUAGE sql STABLE STRICT SECURITY DEFINER ROWS 1
SET search_path = pg_catalog, pg_temp
AS $$
  SELECT u.id, u.tenant_id, t.code, u.username, u.display_name, u.status,
         u.must_change_password, s.session_type, s.auth_level, s.reauthenticated_at,
         s.risk_level, s.risk_action, s.risk_policy_version, s.last_seen_at
  FROM public.auth_session s
  JOIN public.app_user u ON u.tenant_id = s.tenant_id AND u.id = s.user_id
  JOIN public.tenant t ON t.id = u.tenant_id
  WHERE s.token_hash = p_hash AND s.expires_at > greatest(p_now, statement_timestamp())
    AND s.revoked_at IS NULL AND (p_allow_locked OR s.locked_at IS NULL)
    AND t.status = 'active' AND t.deleted_at IS NULL
    AND u.status = 'active' AND u.deleted_at IS NULL AND s.security_epoch = u.security_epoch
$$;
ALTER FUNCTION public.auth_session_identity(text,timestamptz,boolean) OWNER TO pg_database_owner;
REVOKE ALL ON FUNCTION public.auth_session_identity(text,timestamptz,boolean) FROM PUBLIC, edugrade_tenant_runtime;
GRANT EXECUTE ON FUNCTION public.auth_session_identity(text,timestamptz,boolean) TO edugrade_tenant_runtime;

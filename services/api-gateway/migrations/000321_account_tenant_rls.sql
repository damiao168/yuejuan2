-- 网关必须随迁移一起升级。普通请求只读写本租户，后台跨租户任务仍走独立维护池。
ALTER TABLE public.app_user ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.app_user FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.app_user FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));
ALTER TABLE public.tenant ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.tenant FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.tenant FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

-- 会话查询先查验令牌，再关联同租户的有效账号。沿用 000313–000315 的列授权，不授予密码或联系方式。
CREATE POLICY app_user_login_lookup ON public.app_user FOR SELECT TO pg_database_owner
  USING (current_user='pg_database_owner' AND status='active' AND deleted_at IS NULL
         AND (current_setting('edugrade.tenant_id', true) IN ('unscoped',tenant_id::text)
              OR (coalesce(current_setting('edugrade.tenant_id', true),'')=''
                  AND pg_has_role(session_user,'pg_database_owner','MEMBER'))));

-- 同码判断必须看见所有启用的租户。平台目录还要显示已停用学校，但不需要读取租户设置。
CREATE POLICY tenant_directory_lookup ON public.tenant FOR SELECT TO pg_database_owner
  USING (current_user='pg_database_owner' AND deleted_at IS NULL
         AND (status='active' OR current_setting('edugrade.tenant_id',true) IN ('00000000-0000-0000-0000-000000000001','maintenance')
              OR (coalesce(current_setting('edugrade.tenant_id', true),'')=''
                  AND pg_has_role(session_user,'pg_database_owner','MEMBER'))));
GRANT SELECT (created_at) ON public.tenant TO pg_database_owner;

-- 仅平台及显式维护连接可跨校读取目录。无连接器的数据库所有者只用于初始化和离线校验。
CREATE FUNCTION public.platform_tenant_directory()
RETURNS TABLE (id uuid, name text, code text, status text, created_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
  SELECT t.id,t.name,t.code,t.status,t.created_at
  FROM public.tenant t
  WHERE t.deleted_at IS NULL
    AND (current_setting('edugrade.tenant_id',true) IN ('00000000-0000-0000-0000-000000000001','maintenance')
      OR (coalesce(current_setting('edugrade.tenant_id',true),'')=''
          AND pg_has_role(session_user,'pg_database_owner','MEMBER')))
$$;
ALTER FUNCTION public.platform_tenant_directory() OWNER TO pg_database_owner;
REVOKE ALL ON FUNCTION public.platform_tenant_directory() FROM PUBLIC, edugrade_tenant_runtime;
GRANT EXECUTE ON FUNCTION public.platform_tenant_directory() TO edugrade_tenant_runtime;

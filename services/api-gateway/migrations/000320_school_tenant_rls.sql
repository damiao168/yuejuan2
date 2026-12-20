-- 旧网关在确定租户前直接查询学校，会漏掉别名和跨校重码。应用与迁移需要配套升级。
ALTER TABLE public.school ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.school FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.school FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

-- 000313 已限定学校读取列。两个受限入口需要先检查所有租户，再检查调用者是否有权使用结果。
-- 先按来访租户过滤会把跨校重码误判为唯一学校。
CREATE POLICY school_login_lookup ON public.school FOR SELECT TO pg_database_owner
  USING (current_user='pg_database_owner' AND deleted_at IS NULL);
GRANT SELECT (name) ON public.tenant TO pg_database_owner;

CREATE FUNCTION public.auth_login_tenant(p_code text)
RETURNS TABLE (tenant_id uuid)
LANGUAGE sql STABLE STRICT SECURITY DEFINER ROWS 1
SET search_path = pg_catalog, pg_temp
AS $$
  WITH resolved AS (
    SELECT min(t.id::text)::uuid AS id FROM public.tenant t
    WHERE t.status='active' AND t.deleted_at IS NULL
      AND (t.code=p_code OR (p_code<>'platform' AND EXISTS (
        SELECT FROM public.school sc WHERE sc.tenant_id=t.id AND sc.code=p_code
          AND sc.status='active' AND sc.deleted_at IS NULL
      )))
    HAVING count(*)=1
  )
  SELECT id FROM resolved WHERE current_setting('edugrade.tenant_id',true) IN ('unscoped',id::text)
    OR (coalesce(current_setting('edugrade.tenant_id',true),'')=''
        AND pg_has_role(session_user,'pg_database_owner','MEMBER'))
$$;
ALTER FUNCTION public.auth_login_tenant(text) OWNER TO pg_database_owner;
REVOKE ALL ON FUNCTION public.auth_login_tenant(text) FROM PUBLIC,edugrade_tenant_runtime;
GRANT EXECUTE ON FUNCTION public.auth_login_tenant(text) TO edugrade_tenant_runtime;

-- 公开页面只认启用的租户代码，不接受学校别名或平台代码，也不返回内部标识。
CREATE FUNCTION public.school_display_by_code(p_code text)
RETURNS TABLE (code text, name text)
LANGUAGE sql STABLE STRICT SECURITY DEFINER ROWS 1
SET search_path = pg_catalog, pg_temp
AS $$
  SELECT t.code,t.name FROM public.tenant t
  WHERE t.code=p_code AND t.code<>'platform' AND t.status='active' AND t.deleted_at IS NULL
    AND EXISTS (SELECT FROM public.school s WHERE s.tenant_id=t.id AND s.deleted_at IS NULL)
    AND (current_setting('edugrade.tenant_id',true) IN ('unscoped',t.id::text)
      OR (coalesce(current_setting('edugrade.tenant_id',true),'')=''
          AND pg_has_role(session_user,'pg_database_owner','MEMBER')))
$$;
ALTER FUNCTION public.school_display_by_code(text) OWNER TO pg_database_owner;
REVOKE ALL ON FUNCTION public.school_display_by_code(text) FROM PUBLIC,edugrade_tenant_runtime;
GRANT EXECUTE ON FUNCTION public.school_display_by_code(text) TO edugrade_tenant_runtime;

-- 关联账号仍按调用者权限读取。授权落库前再核对一次全局唯一性，防止两次查询之间出现同码学校。
CREATE OR REPLACE FUNCTION public.auth_wechat_account(p_code text, p_app text, p_union text, p_open text, p_tenant uuid)
RETURNS TABLE (id uuid) LANGUAGE sql STABLE STRICT SECURITY INVOKER
SET search_path = pg_catalog, pg_temp
AS $$
  WITH candidates AS (
    SELECT DISTINCT u.id
    FROM public.wechat_identity wi
    JOIN public.tenant t ON t.id=wi.tenant_id AND t.status='active' AND t.deleted_at IS NULL
    JOIN public.app_user u ON u.tenant_id=wi.tenant_id AND u.id=wi.user_id AND u.status='active' AND u.deleted_at IS NULL
    LEFT JOIN public.school sc ON sc.tenant_id=u.tenant_id AND sc.id=u.school_id
    WHERE (t.code=p_code OR (sc.code=p_code AND p_code<>'platform' AND sc.status='active' AND sc.deleted_at IS NULL))
      AND wi.tenant_id=p_tenant AND wi.app_id=p_app AND wi.deleted_at IS NULL
      AND ((p_union<>'' AND wi.union_id=p_union) OR (p_open<>'' AND wi.open_id=p_open))
      AND EXISTS (SELECT FROM public.auth_login_tenant(p_code) resolved WHERE resolved.tenant_id=p_tenant)
  )
  SELECT candidate.id FROM candidates candidate WHERE (SELECT count(*) FROM candidates)=1
$$;

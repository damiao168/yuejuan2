-- 保留已有活动，不重放历史审计。升级后平台入口先验证学校，再按目标租户查询活动。
-- 迁移与新网关配套发布，旧网关仍以平台租户查询时看不到学校活动。
ALTER TABLE public.activity_event ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.activity_event FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.activity_event FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

-- 运行角色只读活动。触发器临时绑定审计所属的租户，沿用原有白名单和按审计 ID 去重的规则。
-- 绑定与投影同处异常子事务。投影写入出错时回滚该段并恢复原作用域，外层仍可提交审计。
CREATE OR REPLACE FUNCTION public.project_key_activity_trigger()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, public, pg_temp
AS $$
DECLARE previous_scope text := current_setting('edugrade.tenant_id',true);
BEGIN
  -- 审计表尚未强制租户隔离。普通请求缺少作用域或写错租户时，不允许借投影函数写入目标学校。
  -- 维护池可跨校追加；未设置租户参数的库所有者仍可按原流程导入历史审计。
  IF TG_RELID <> 'public.audit_log'::regclass OR TG_OP <> 'INSERT' OR TG_WHEN <> 'AFTER' THEN
    RETURN NEW;
  END IF;
  IF NOT COALESCE(public.edugrade_tenant_matches(NEW.tenant_id),false)
    AND NOT (COALESCE(previous_scope,'')='' AND pg_has_role(session_user,'pg_database_owner','MEMBER')) THEN
    RETURN NEW;
  END IF;
  PERFORM set_config('edugrade.tenant_id',NEW.tenant_id::text,true);
  PERFORM public.project_key_activity(NEW.id);
  PERFORM set_config('edugrade.tenant_id',COALESCE(previous_scope,''),true);
  RETURN NEW;
EXCEPTION WHEN OTHERS THEN
  RETURN NEW;
END $$;

ALTER FUNCTION public.project_key_activity(uuid) SET search_path = pg_catalog, public, pg_temp;
REVOKE INSERT,UPDATE,DELETE,TRUNCATE ON public.activity_event FROM PUBLIC,edugrade_tenant_runtime;
REVOKE EXECUTE ON FUNCTION public.project_key_activity(uuid),public.project_key_activity_trigger() FROM PUBLIC,edugrade_tenant_runtime;

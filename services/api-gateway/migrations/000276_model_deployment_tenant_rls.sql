-- 兼容部署目录按已授权的目标学校读取，评分材料按任务租户读取。
-- 保留现有部署、审批引用及同租户外键，跨租户清单需要显式维护作用域。
ALTER TABLE public.model_deployment ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.model_deployment FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.model_deployment FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));

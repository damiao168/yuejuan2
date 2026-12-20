-- 平台巡检通过维护作用域读取整轮结果，孤立对象没有资产归属，因此 tenant_id 可以为空。
-- 普通租户只访问有本租户归属的发现项。保留历史台账及现有资产归属检查。
ALTER TABLE public.file_reconciliation_finding ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.file_reconciliation_finding FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.file_reconciliation_finding FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));

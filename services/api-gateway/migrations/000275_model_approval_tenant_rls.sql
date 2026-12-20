-- 模型审批使用已授权的目标租户。评分材料消费仍使用任务或签名许可验证后的租户。
-- 存量审批原样保留；评估作废触发器在同一租户事务内撤销关联审批。
ALTER TABLE public.model_approval ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.model_approval FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.model_approval FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));

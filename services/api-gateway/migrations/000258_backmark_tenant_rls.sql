-- 回评批次、条目和候选分沿用存量行的非空 tenant_id，无需回填。
-- 回评流程和质量看板沿用请求租户。发布在本事务内读取质量看板。
-- 跨租户维护沿用既有显式维护作用域。
-- 审计归属投影沿用 000223 临时绑定事件租户的方式。
ALTER TABLE public.backmark_batch ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.backmark_batch FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.backmark_batch FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.backmark_item ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.backmark_item FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.backmark_item FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.backmark_grade ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.backmark_grade FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.backmark_grade FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

-- 复评任务、明细、领域事件和旧申诉调分沿用存量行的 tenant_id，无需回填。
-- 申诉重开触发器在同租户事务中读取复评和重开事件；审计归属投影沿用 000223 绑定事件租户。
ALTER TABLE public.regrade_job ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.regrade_job FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.regrade_job FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.regrade_item ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.regrade_item FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.regrade_item FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.regrade_event ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.regrade_event FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.regrade_event FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.question_appeal_event ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.question_appeal_event FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.question_appeal_event FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.score_adjustment ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.score_adjustment FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.score_adjustment FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

-- 答案分组及其成员、抽检、决策和候选沿用存量行已有的非空 tenant_id，无需回填。
-- 候选版本和归档触发器在同租户事务中读取父分组；审计归属投影由 000223 暂时绑定审计事件租户。
ALTER TABLE public.answer_group ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.answer_group FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.answer_group FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.answer_group_member ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.answer_group_member FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.answer_group_member FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.answer_group_sample_review ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.answer_group_sample_review FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.answer_group_sample_review FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.answer_group_decision ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.answer_group_decision FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.answer_group_decision FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.answer_group_automation_candidate ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.answer_group_automation_candidate FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.answer_group_automation_candidate FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

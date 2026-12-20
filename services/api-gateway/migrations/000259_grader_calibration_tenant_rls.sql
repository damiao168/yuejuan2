-- 阅卷校准策略、会话、作答和资格沿用存量行的非空 tenant_id，无需回填。
-- 标准卷审批或退役在请求租户事务内撤销本题资格，发布事务沿用同一作用域读取校准摘要。
-- 审计归属投影沿用 000223 暂时绑定事件租户，跨租户维护仍使用显式维护作用域。
ALTER TABLE public.grader_calibration_policy ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.grader_calibration_policy FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.grader_calibration_policy FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.grader_calibration_session ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.grader_calibration_session FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.grader_calibration_session FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.grader_calibration_attempt ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.grader_calibration_attempt FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.grader_calibration_attempt FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.grader_question_qualification ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.grader_question_qualification FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.grader_question_qualification FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

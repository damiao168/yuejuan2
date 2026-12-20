-- 双评策略、会话、阅卷质量窗口和事件均有非空 tenant_id，升级沿用现有归属，无需回填。
-- 评分回调从工作任务的租约绑定目标租户；后台续作沿用显式维护作用域，续办取消时逐租户绑定。
-- 质量刷新和发布摘要沿用请求租户。000223 的审计投影仍临时绑定事件租户来解析精确目标。
ALTER TABLE public.double_mark_policy ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.double_mark_policy FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.double_mark_policy FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.double_mark_session ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.double_mark_session FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.double_mark_session FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.grader_quality_window ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.grader_quality_window FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.grader_quality_window FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.grading_quality_incident ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.grading_quality_incident FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.grading_quality_incident FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

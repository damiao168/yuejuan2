-- 评估观察和派生指标沿用现有租户归属，无需回填。评估和校准请求先绑定已授权的租户。
-- 进程启动会跨租户检查评估运行的审批依据，所以这一批只保护明细和派生结果。
ALTER TABLE public.grading_evaluation_observation ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.grading_evaluation_observation FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.grading_evaluation_observation FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.grading_evaluation_response_difficulty ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.grading_evaluation_response_difficulty FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.grading_evaluation_response_difficulty FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.grading_evaluation_slice_metric ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.grading_evaluation_slice_metric FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.grading_evaluation_slice_metric FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

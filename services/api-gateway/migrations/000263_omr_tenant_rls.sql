-- 识别运行、校准会话及样本已有非空租户和组合外键。沿用存量归属，无需回填。
-- 校准和模板复制使用请求租户，结果和失败回调先由任务租约绑定目标租户。
-- 评分协调器沿用专用维护作用域。000223 的学校审计投影先绑定事件租户，再解析识别运行。
ALTER TABLE public.omr_run ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.omr_run FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.omr_run FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.omr_calibration_session ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.omr_calibration_session FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.omr_calibration_session FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.omr_calibration_case ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.omr_calibration_case FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.omr_calibration_case FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

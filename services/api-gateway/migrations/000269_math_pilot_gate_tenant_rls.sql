-- 试点评估随已认证请求的租户追加，保留存量指标、阈值和判断，不重算历史结果。
-- 沿用显式维护作用域，既有触发器继续限制修改和删除。
ALTER TABLE public.math_pilot_gate_evaluation ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.math_pilot_gate_evaluation FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.math_pilot_gate_evaluation FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));

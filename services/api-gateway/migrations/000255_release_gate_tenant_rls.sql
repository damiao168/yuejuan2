-- 发布门禁四表沿用现有租户归属。预览、豁免和最终发布使用已认证的租户上下文。
-- 审计投影先绑定事件租户再解析证据和豁免目标，保留现有旁表的学校归属。
ALTER TABLE public.release_gate_policy ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.release_gate_policy FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.release_gate_policy FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.release_gate_evidence ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.release_gate_evidence FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.release_gate_evidence FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.release_gate_waiver_request ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.release_gate_waiver_request FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.release_gate_waiver_request FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.release_gate_waiver_decision ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.release_gate_waiver_decision FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.release_gate_waiver_decision FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

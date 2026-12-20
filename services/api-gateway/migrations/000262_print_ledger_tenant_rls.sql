-- 已签发的批次、纸张序列和条码页已有非空租户及组合外键，存量台账无需回填。
-- 打印和扫码请求使用登录用户租户。异步打印包从已领取作业切回作业租户后读取台账。
-- 跨租户维护沿用专用维护连接；打印包领取、续租和过期回收继续复用现有 export_job。
ALTER TABLE public.answer_sheet_print_batch ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.answer_sheet_print_batch FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.answer_sheet_print_batch FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.answer_sheet_print_sheet ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.answer_sheet_print_sheet FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.answer_sheet_print_sheet FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.answer_sheet_print_page ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.answer_sheet_print_page FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.answer_sheet_print_page FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

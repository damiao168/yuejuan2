-- 人工校正沿用采集页租户，预览 Worker 先验证租约，再按任务租户上传图像和提交结果。
-- 显式维护沿用通用作用域。迁移保留历史校正、证据引用和既有表授权。
ALTER TABLE public.page_registration_correction ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.page_registration_correction FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.page_registration_correction FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));
